package server

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/sreyun/docker-registry-mirrors/internal/names"
	"github.com/sreyun/docker-registry-mirrors/internal/registry"
	"github.com/sreyun/docker-registry-mirrors/internal/targets"
)

// IndexItem 与 GitHub 版的 images.json 格式一致，swr-mirror search 可以直接使用。
type IndexItem struct {
	Kind   string   `json:"kind"` // image | model（Ollama）| hf | file
	Source string   `json:"source"`
	Tags   []string `json:"tags"`
	Size   int64    `json:"size"`
}

type catalog struct {
	cfg     *Config
	store   *Store
	targets *targetStore

	mu      sync.Mutex
	items   []IndexItem
	source  string // registry | history
	expires time.Time
}

// Invalidate 在任务结束后调用，下次请求重新生成。
func (c *catalog) Invalidate() {
	c.mu.Lock()
	c.expires = time.Time{}
	c.mu.Unlock()
}

// Get 返回已同步内容清单（缓存 1 分钟）。
// 优先读取目标仓库的 /v2/_catalog（registry:2、Harbor 等）；不支持该接口的仓库（如华为云 SWR）按任务记录生成。
func (c *catalog) Get(ctx context.Context) ([]IndexItem, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Now().Before(c.expires) {
		return c.items, c.source
	}
	items, err := c.fromRegistry(ctx)
	c.source = "registry"
	if err != nil { // 不支持列目录（华为云 SWR 等）、flat 布局（无法还原原始路径）或还没有目标仓库
		items, c.source = c.fromHistory(), "history"
	}
	// 大小来自任务记录（每个标签最近一次同步的大小；列表里显示第一个标签的）
	var sizes map[string]int64
	if c.store != nil {
		sizes = sizesFromHistory(c.store.List(0))
	}
	for i := range items {
		it := &items[i]
		for _, t := range it.Tags {
			if n, ok := sizes[it.Kind+" "+it.Source+" "+t]; ok {
				it.Size = n
				break
			}
		}
	}
	c.items, c.expires = items, time.Now().Add(time.Minute)
	return c.items, c.source
}

func (c *catalog) client(t targets.Target) *registry.Client { return targetClient(t, c.cfg.Version) }

func (c *catalog) fromRegistry(ctx context.Context) ([]IndexItem, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	t, ok := c.targets.Get().Primary()
	if !ok {
		return nil, errors.New("没有目标仓库")
	}
	if t.Layout == targets.LayoutFlat {
		return nil, errors.New("flat 布局无法还原原始路径")
	}
	cl := c.client(t)
	repos, err := cl.Catalog(ctx, 50000)
	if err != nil {
		return nil, err
	}
	prefix := t.Namespace + "/"
	var (
		items []IndexItem
		mu    sync.Mutex
		wg    sync.WaitGroup
		sem   = make(chan struct{}, 8)
	)
	for _, full := range repos {
		name, ok := strings.CutPrefix(full, prefix)
		if !ok {
			continue
		}
		kind, source, ok := classifyRepo(name)
		if !ok {
			continue
		}
		wg.Add(1)
		go func(full, kind, source string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			tags, err := cl.Tags(ctx, full, 200)
			if err != nil || len(tags) == 0 {
				return // 标签全部删除后仓库仍会出现在目录里
			}
			sort.Strings(tags)
			mu.Lock()
			items = append(items, IndexItem{Kind: kind, Source: source, Tags: tags})
			mu.Unlock()
		}(full, kind, source)
	}
	wg.Wait()
	sortItems(items)
	return items, nil
}

// fromHistory 按成功任务的记录生成清单（实际同步的条目由 prepare 输出，已规范化）。
func (c *catalog) fromHistory() []IndexItem {
	byKey := map[string]*IndexItem{}
	add := func(kind, source, tag string) {
		k := kind + " " + source
		it := byKey[k]
		if it == nil {
			it = &IndexItem{Kind: kind, Source: source}
			byKey[k] = it
		}
		for _, t := range it.Tags {
			if t == tag {
				return
			}
		}
		it.Tags = append(it.Tags, tag)
	}
	jobs := c.store.List(0)
	for i := len(jobs) - 1; i >= 0; i-- {
		j := jobs[i]
		if j.Status != StatusSucceeded && len(j.Results) == 0 {
			continue
		}
		items := j.Items
		if len(j.Results) > 0 { // 有结构化结果时只统计成功的条目（部分失败的任务也会计入成功的部分）
			items = nil
			for _, r := range j.Results {
				if r.OK {
					items = append(items, r.Item)
				}
			}
		}
		for _, item := range items {
			if kind, source, tag, ok := indexKey(j.Kind, item); ok {
				add(kind, source, tag)
			}
		}
	}
	items := make([]IndexItem, 0, len(byKey))
	for _, it := range byKey {
		items = append(items, *it)
	}
	sortItems(items)
	return items
}

// indexKey 把任务条目（prepare 输出的规范写法）换成清单中的类别、来源与标签。
func indexKey(jobKind, item string) (kind, source, tag string, ok bool) {
	switch jobKind {
	case "image":
		repo, tag := names.SplitRef(item)
		kind := "image"
		if strings.HasPrefix(repo, names.OllamaHost+"/") {
			kind = "model"
		}
		return kind, repo, tag, true
	case "hf":
		name, rev, _ := strings.Cut(strings.TrimPrefix(item, "huggingface.co/"), "@")
		if rev == "" {
			rev = "main"
		}
		return "hf", "huggingface.co/" + strings.ToLower(name), rev, true
	case "file":
		if _, repo, tag, _, err := names.File(item); err == nil {
			return "file", strings.TrimPrefix(repo, "files/"), tag, true
		}
	}
	return "", "", "", false
}

// classifyRepo 判断命名空间下的仓库是否由同步创建，并给出类别与来源（与 build-index.py 规则一致）。
func classifyRepo(name string) (kind, source string, ok bool) {
	kind, rest := "image", name
	switch {
	case strings.HasPrefix(name, "files/"):
		kind, rest = "file", strings.TrimPrefix(name, "files/")
	case strings.HasPrefix(name, "models/huggingface.co/"):
		kind, rest = "hf", strings.TrimPrefix(name, "models/")
	}
	host, path, found := strings.Cut(rest, "/")
	if !found || path == "" || !(strings.Contains(host, ".") || strings.Contains(host, ":")) {
		return "", "", false
	}
	if kind == "image" && host == names.OllamaHost {
		kind = "model"
	}
	return kind, rest, true
}

func sortItems(items []IndexItem) {
	sort.Slice(items, func(i, j int) bool {
		if items[i].Kind != items[j].Kind {
			return items[i].Kind < items[j].Kind
		}
		return items[i].Source < items[j].Source
	})
}
