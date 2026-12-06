package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/sreyun/docker-registry-mirrors/internal/names"
	"github.com/sreyun/docker-registry-mirrors/internal/progress"
)

type indexItem struct {
	Kind   string   `json:"kind"`
	Source string   `json:"source"`
	Tags   []string `json:"tags"`
	Size   int64    `json:"size"`
}

type index struct {
	Images []indexItem `json:"images"`
}

var kindLabel = map[string]string{"image": "镜像", "model": "Ollama", "hf": "HF 模型", "file": "文件"}

func runSearch(args []string) error {
	f := newFlags("search", "[关键字]...", "搜索已同步的镜像、Ollama / HuggingFace 模型与文件（多个关键字需同时匹配）")
	kind := f.String("kind", "", "只看某一类：image、ollama、hf、file")
	limit := f.Int("n", 30, "最多显示的条数")
	pos, err := f.parse(args)
	if err != nil {
		return err
	}
	want := map[string]string{"": "", "image": "image", "ollama": "model", "model": "model", "hf": "hf", "file": "file"}
	k, ok := want[strings.ToLower(*kind)]
	if !ok {
		return fmt.Errorf("--kind 只能是 image、ollama、hf、file")
	}

	idx, err := fetchIndex()
	if err != nil {
		return err
	}
	var hits []indexItem
	for _, it := range idx.Images {
		if k != "" && it.Kind != k {
			continue
		}
		matched := true
		for _, kw := range pos {
			if !strings.Contains(strings.ToLower(it.Source), strings.ToLower(kw)) {
				matched = false
				break
			}
		}
		if matched {
			hits = append(hits, it)
		}
	}
	if len(hits) == 0 {
		fmt.Fprintf(os.Stderr, "没有找到匹配的内容。可以提交同步请求：swr-mirror request <名称或地址>\n")
		return nil
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].Kind < hits[j].Kind })
	for i, it := range hits {
		if i >= *limit {
			fmt.Printf("…… 还有 %d 条，可以用更具体的关键字或 -n 调整\n", len(hits)-*limit)
			break
		}
		tags := it.Tags
		more := ""
		if len(tags) > 4 {
			tags, more = tags[:4], fmt.Sprintf(" 等 %d 个", len(it.Tags))
		}
		size := "" // 私有化同步服务的清单不含大小
		if it.Size > 0 {
			size = "  " + progress.Human(it.Size)
		}
		fmt.Printf("[%s] %s%s  标签：%s%s\n", kindLabel[it.Kind], it.Source, size, strings.Join(tags, ", "), more)
		if cmd := pullCommand(it); cmd != "" {
			fmt.Printf("    %s\n", cmd)
		}
	}
	return nil
}

// pullCommand 给出获取该条目第一个标签的命令。
func pullCommand(it indexItem) string {
	if len(it.Tags) == 0 {
		return ""
	}
	tag := it.Tags[0]
	switch it.Kind {
	case "image":
		return "swr-mirror image " + it.Source + ":" + tag
	case "model":
		return "swr-mirror ollama " + strings.TrimPrefix(strings.TrimPrefix(it.Source, names.OllamaHost+"/"), "library/") + ":" + tag
	case "hf":
		return "swr-mirror hf " + strings.TrimPrefix(it.Source, "huggingface.co/")
	case "file":
		if rel, file, ok := strings.Cut(tag, "__"); ok && strings.HasPrefix(it.Source, "github.com/") {
			return "swr-mirror file https://" + it.Source + "/releases/download/" + rel + "/" + file
		}
	}
	return ""
}

// fetchIndex 同时请求 GitHub 与 jsDelivr 上的 images.json，取先返回的一个。
func fetchIndex() (*index, error) {
	urls := []string{
		"https://raw.githubusercontent.com/" + repoName() + "/main/images.json",
		"https://cdn.jsdelivr.net/gh/" + repoName() + "@main/images.json",
	}
	if u := serverURL(); u != "" { // 私有化同步服务提供同样格式的清单
		urls = []string{u + "/api/index.json"}
	}
	if u := os.Getenv(envIndexURL); u != "" {
		urls = []string{u}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	type result struct {
		idx *index
		err error
	}
	ch := make(chan result, len(urls))
	for _, u := range urls {
		go func(u string) {
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
			req.Header.Set("User-Agent", "swr-mirror/"+version)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				ch <- result{err: err}
				return
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				ch <- result{err: fmt.Errorf("%s：HTTP %d", u, resp.StatusCode)}
				return
			}
			var idx index
			if err := json.NewDecoder(resp.Body).Decode(&idx); err != nil {
				ch <- result{err: err}
				return
			}
			ch <- result{idx: &idx}
		}(u)
	}
	var errs []error
	for range urls {
		r := <-ch
		if r.err == nil {
			return r.idx, nil
		}
		errs = append(errs, r.err)
	}
	return nil, fmt.Errorf("获取已同步清单失败：%w", errors.Join(errs...))
}
