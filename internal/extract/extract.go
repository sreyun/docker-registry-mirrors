// Package extract 从 Kubernetes 清单、Helm Chart（values.yaml、模板渲染结果或 .tgz 包）、docker-compose 文件、
// Dockerfile 等内容中找出引用的镜像，用于批量同步。只做文本层面的识别（不依赖 YAML 解析库，也不渲染模板）：
//
//   - image: nginx:1.27（Kubernetes、docker-compose、渲染后的 Helm 模板）
//   - "image": "nginx:1.27"（JSON）
//   - FROM [--platform=…] nginx:1.27 [AS build]（Dockerfile）
//   - Helm values 中的 image: {registry, repository, tag, digest} 结构
//
// 含模板语法（{{ }}）或没有默认值的环境变量（${TAG}）的引用无法确定，跳过并给出说明。
package extract

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"sort"
	"strings"

	"github.com/sreyun/docker-registry-mirrors/internal/names"
)

// Result 是提取结果。
type Result struct {
	Images   []string `json:"images"`   // 规范化后的镜像引用，按出现顺序去重
	Warnings []string `json:"warnings"` // 无法确定的引用
}

const (
	maxFiles     = 2000
	maxFileBytes = 8 << 20
	maxTotal     = 64 << 20
)

// Extract 识别 data 中引用的镜像；name 为文件名（用于识别 Dockerfile 与 .tgz），可为空。
// gzip 压缩的 tar 包（Helm Chart）会逐个检查其中的 YAML / JSON / Dockerfile。
func Extract(name string, data []byte) (Result, error) {
	c := &collector{seen: map[string]bool{}, warned: map[string]bool{}}
	if len(data) > 2 && data[0] == 0x1f && data[1] == 0x8b {
		if err := c.archive(data); err != nil {
			return Result{}, err
		}
	} else {
		c.text(name, string(data))
	}
	if c.res.Images == nil {
		c.res.Images = []string{}
	}
	if c.res.Warnings == nil {
		c.res.Warnings = []string{}
	}
	return c.res, nil
}

type collector struct {
	res    Result
	seen   map[string]bool
	warned map[string]bool
}

func (c *collector) archive(data []byte) error {
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("解压失败：%w", err)
	}
	tr := tar.NewReader(io.LimitReader(gz, maxTotal))
	n := 0
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("读取压缩包失败：%w", err)
		}
		if h.Typeflag != tar.TypeReg || h.Size > maxFileBytes {
			continue
		}
		base := strings.ToLower(path.Base(h.Name))
		ext := path.Ext(base)
		if ext != ".yaml" && ext != ".yml" && ext != ".json" && ext != ".tpl" && !strings.HasPrefix(base, "dockerfile") {
			continue
		}
		if n++; n > maxFiles {
			return nil
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			return fmt.Errorf("读取 %s 失败：%w", h.Name, err)
		}
		c.text(h.Name, string(b))
	}
}

var (
	imageLineRE = regexp.MustCompile(`^\s*(?:-\s+)?["']?image["']?\s*:\s*(.*)$`)
	jsonImageRE = regexp.MustCompile(`"image"\s*:\s*"([^"]+)"`)
	fromRE      = regexp.MustCompile(`(?i)^\s*FROM\s+(?:--\S+\s+)*(\S+)(?:\s+AS\s+(\S+))?`)
	keyRE       = regexp.MustCompile(`^(\s*)(?:-\s+)?["']?([A-Za-z0-9_.-]+)["']?\s*:\s*(.*)$`)
	envRE       = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(?::?-([^}]*))?\}`)
)

func (c *collector) text(name, s string) {
	base := strings.ToLower(path.Base(name))
	s = strings.ReplaceAll(s, "\r", "")
	if strings.HasPrefix(base, "dockerfile") || strings.HasSuffix(base, ".dockerfile") || looksLikeDockerfile(s) {
		c.dockerfile(s)
		return
	}
	for _, m := range jsonImageRE.FindAllStringSubmatch(s, -1) {
		c.add(m[1], name)
	}
	lines := strings.Split(s, "\n")
	for _, line := range lines {
		if m := imageLineRE.FindStringSubmatch(line); m != nil {
			v := scalar(m[1])
			if v != "" && (strings.HasPrefix(v, "{{") || !strings.HasPrefix(v, "{")) && !strings.HasPrefix(v, "[") { // 跳过流式映射 / 列表
				c.add(v, name)
			}
		}
	}
	c.helmValues(lines, name)
}

func looksLikeDockerfile(s string) bool {
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		return fromRE.MatchString(l) || strings.HasPrefix(strings.ToUpper(l), "ARG ")
	}
	return false
}

func (c *collector) dockerfile(s string) {
	stages := map[string]bool{}
	args := map[string]string{}
	for _, l := range strings.Split(s, "\n") {
		t := strings.TrimSpace(l)
		if up := strings.ToUpper(t); strings.HasPrefix(up, "ARG ") {
			if k, v, ok := strings.Cut(strings.TrimSpace(t[4:]), "="); ok {
				args[strings.TrimSpace(k)] = scalar(v)
			}
			continue
		}
		m := fromRE.FindStringSubmatch(t)
		if m == nil {
			continue
		}
		ref := m[1]
		ref = envRE.ReplaceAllStringFunc(ref, func(x string) string {
			sm := envRE.FindStringSubmatch(x)
			if v, ok := args[sm[1]]; ok && v != "" {
				return v
			}
			return x
		})
		if m[2] != "" {
			stages[strings.ToLower(m[2])] = true
		}
		if strings.EqualFold(ref, "scratch") || stages[strings.ToLower(ref)] {
			continue
		}
		c.add(ref, "Dockerfile")
	}
}

// helmValues 识别 values.yaml 中的 image: {registry, repository, tag, digest} 结构（含 global.imageRegistry）。
func (c *collector) helmValues(lines []string, name string) {
	type block struct {
		indent int
		key    string
		vals   map[string]string
	}
	var stack []*block
	global := ""
	flush := func(b *block) {
		repo := b.vals["repository"]
		if repo == "" || strings.Contains(repo, "{{") {
			return
		}
		reg := b.vals["registry"]
		if reg == "" {
			reg = global
		}
		ref := repo
		if reg != "" && !strings.Contains(strings.SplitN(repo, "/", 2)[0], ".") {
			ref = reg + "/" + repo
		}
		switch {
		case b.vals["digest"] != "":
			ref += "@" + b.vals["digest"]
		case b.vals["tag"] != "":
			ref += ":" + b.vals["tag"]
		default:
			c.warn(fmt.Sprintf("%s：%s 没有指定标签（Chart 通常默认使用 appVersion），请手动补上", name, ref))
			return
		}
		c.add(ref, name)
	}
	for _, line := range lines {
		if strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		m := keyRE.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		indent := len(m[1])
		if strings.Contains(line[:len(m[1])+2], "- ") {
			indent += 2 // 列表项中的键
		}
		for len(stack) > 0 && stack[len(stack)-1].indent >= indent {
			flush(stack[len(stack)-1])
			stack = stack[:len(stack)-1]
		}
		key, val := strings.ToLower(m[2]), scalar(m[3])
		if key == "imageregistry" && val != "" {
			global = val
		}
		if len(stack) > 0 {
			switch key {
			case "registry", "repository", "tag", "digest":
				stack[len(stack)-1].vals[key] = val
			}
		}
		if val == "" { // 下一级是映射
			stack = append(stack, &block{indent: indent, key: key, vals: map[string]string{}})
		}
	}
	for i := len(stack) - 1; i >= 0; i-- {
		flush(stack[i])
	}
}

// scalar 去掉 YAML 标量的引号与行尾注释。
func scalar(v string) string {
	v = strings.TrimSpace(v)
	if strings.HasPrefix(v, `"`) || strings.HasPrefix(v, `'`) {
		q := v[:1]
		if i := strings.Index(v[1:], q); i >= 0 {
			return v[1 : i+1]
		}
		return strings.Trim(v, q)
	}
	if i := strings.Index(v, " #"); i >= 0 {
		v = v[:i]
	}
	return strings.TrimSpace(v)
}

func (c *collector) add(raw, from string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return
	}
	if strings.Contains(raw, "{{") || strings.Contains(raw, "}}") {
		c.warn(fmt.Sprintf("%s：%s 含模板语法，请先用 helm template 渲染", from, clip(raw)))
		return
	}
	// docker-compose 的 ${VAR:-默认值}：用默认值；没有默认值的无法确定
	unresolved := false
	raw = envRE.ReplaceAllStringFunc(raw, func(x string) string {
		sm := envRE.FindStringSubmatch(x)
		if strings.Contains(x, "-") && sm[2] != "" {
			return sm[2]
		}
		unresolved = true
		return x
	})
	if unresolved || strings.Contains(raw, "$") {
		c.warn(fmt.Sprintf("%s：%s 含没有默认值的变量，请手动填写", from, clip(raw)))
		return
	}
	ref, err := names.Image(raw)
	if err != nil {
		c.warn(fmt.Sprintf("%s：%s 不是有效的镜像名", from, clip(raw)))
		return
	}
	if !c.seen[ref] {
		c.seen[ref] = true
		c.res.Images = append(c.res.Images, ref)
	}
}

func (c *collector) warn(w string) {
	if !c.warned[w] && len(c.res.Warnings) < 200 {
		c.warned[w] = true
		c.res.Warnings = append(c.res.Warnings, w)
	}
}

func clip(s string) string {
	if r := []rune(s); len(r) > 120 {
		return string(r[:120]) + "…"
	}
	return s
}

// Sorted 返回排序后的副本（测试与展示用）。
func Sorted(in []string) []string {
	out := append([]string(nil), in...)
	sort.Strings(out)
	return out
}
