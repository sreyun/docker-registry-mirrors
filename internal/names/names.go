// Package names 把用户输入规范化为镜像仓库中的路径。
//
// 规则必须与同步工作流保持一致：
//   - 镜像 / Ollama：.github/scripts/sync-image.sh 的 normalize 与 REF_RE
//   - 文件：.github/scripts/sync-file.sh 的 normalize_url 与 map_url
//   - HuggingFace：.github/scripts/sync-hf.sh 的 normalize 与 valid
package names

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
)

// OllamaHost 是 Ollama 官方模型仓库。
const OllamaHost = "registry.ollama.ai"

var (
	refRE = regexp.MustCompile(`^[a-z0-9]+([.-][a-z0-9]+)*(:[0-9]{1,5})?(/[a-z0-9]+(([._]|__|-+)[a-z0-9]+)*)+(:[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}|@sha256:[a-f0-9]{64})$`)
	space = regexp.MustCompile(`\s+`)
)

// Image 规范化镜像名：补全 docker.io、library/ 与 latest，ollama.com 映射到 registry.ollama.ai。
// 返回形如 docker.io/library/nginx:1.27 的完整引用。
func Image(in string) (string, error) {
	img := space.ReplaceAllString(in, "")
	img = strings.TrimPrefix(img, "docker://")
	if i := strings.Index(img, "://"); i >= 0 && (strings.HasPrefix(img, "http://") || strings.HasPrefix(img, "https://")) {
		img = img[i+3:]
	}
	first, _, hasSlash := strings.Cut(img, "/")
	if !hasSlash || (!strings.Contains(first, ".") && !strings.Contains(first, ":") && first != "localhost") {
		img = "docker.io/" + img
	}
	first, rest, _ := strings.Cut(img, "/")
	switch first {
	case "index.docker.io", "registry-1.docker.io":
		first = "docker.io"
	case "ollama.com", "www.ollama.com":
		first = OllamaHost
	}
	if (first == "docker.io" || first == OllamaHost) && !strings.Contains(rest, "/") {
		rest = "library/" + rest
	}
	img = first + "/" + rest
	last := img[strings.LastIndex(img, "/")+1:]
	if !strings.Contains(last, ":") && !strings.Contains(img, "@sha256:") {
		img += ":latest"
	}
	if !refRE.MatchString(img) {
		return "", fmt.Errorf("镜像名不合法：%q（格式：域名/路径:标签，例如 docker.io/vllm/vllm-openai:latest）", in)
	}
	return img, nil
}

// SplitRef 把完整引用拆成仓库与标签（或 sha256 摘要）。
func SplitRef(ref string) (repo, tag string) {
	if i := strings.Index(ref, "@"); i >= 0 {
		return ref[:i], ref[i+1:]
	}
	i := strings.LastIndex(ref, ":")
	if i > strings.LastIndex(ref, "/") {
		return ref[:i], ref[i+1:]
	}
	return ref, "latest"
}

// Ollama 规范化 Ollama 模型名，返回 namespace/model 与标签，例如 qwen3:0.6b → library/qwen3、0.6b。
func Ollama(in string) (name, tag string, err error) {
	ref, err := Image(strings.TrimPrefix(strings.TrimPrefix(space.ReplaceAllString(in, ""), "https://"), "http://"))
	if err == nil && !strings.HasPrefix(ref, OllamaHost+"/") {
		// 省略了域名：按 Ollama 官方模型处理
		ref, err = Image(OllamaHost + "/" + strings.TrimPrefix(ref, "docker.io/"))
	}
	if err != nil {
		return "", "", fmt.Errorf("模型名不合法：%q（例如 qwen3:0.6b、huihui_ai/qwen3-abliterated:8b）", in)
	}
	repo, tag := SplitRef(strings.TrimPrefix(ref, OllamaHost+"/"))
	if strings.HasPrefix(tag, "sha256:") || strings.Count(repo, "/") != 1 {
		return "", "", fmt.Errorf("模型名不合法：%q", in)
	}
	return repo, tag, nil
}

var (
	hfNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,95}/[A-Za-z0-9][A-Za-z0-9._-]{0,95}$`)
	hfRevRE  = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,99}$`)
)

// HF 规范化 HuggingFace 模型名，支持网址、/tree/<分支> 与 @<分支>。返回 org/name 与版本（默认 main）。
func HF(in string) (name, rev string, err error) {
	s := space.ReplaceAllString(in, "")
	s = strings.TrimPrefix(strings.TrimPrefix(s, "http://"), "https://")
	s = strings.TrimPrefix(s, "www.")
	for _, p := range []string{"huggingface.co/", "hf.co/"} {
		s = strings.TrimPrefix(s, p)
	}
	s = strings.TrimSuffix(s, "/")
	rev = "main"
	if i := strings.Index(s, "/tree/"); i >= 0 {
		s, rev = s[:i], s[i+len("/tree/"):]
	}
	if i := strings.Index(s, "@"); i >= 0 {
		s, rev = s[:i], s[i+1:]
	}
	if !hfNameRE.MatchString(s) || !hfRevRE.MatchString(rev) || strings.Contains(s, "..") {
		return "", "", fmt.Errorf("模型名不合法：%q（格式：组织/模型，例如 Qwen/Qwen3-0.6B）", in)
	}
	return s, rev, nil
}

// HFRepo 返回 HuggingFace 模型在镜像仓库中的路径（小写）。
func HFRepo(name string) string { return "models/huggingface.co/" + strings.ToLower(name) }

var fileURLRE = regexp.MustCompile(`^https://github\.com/([A-Za-z0-9][A-Za-z0-9-]{0,38})/([A-Za-z0-9][A-Za-z0-9._-]{0,99})/releases/download/([A-Za-z0-9._+%-]{1,128})/([A-Za-z0-9._+%-]{1,200})$`)
var tagUnsafe = regexp.MustCompile(`[^A-Za-z0-9_.-]`)

// File 把 GitHub Release 附件地址映射为镜像仓库中的路径与标签，并返回文件名。
func File(in string) (url, repo, tag, filename string, err error) {
	u := space.ReplaceAllString(in, "")
	switch {
	case strings.HasPrefix(u, "github.com/"):
		u = "https://" + u
	case strings.HasPrefix(u, "http://github.com/"):
		u = "https://" + strings.TrimPrefix(u, "http://")
	}
	if i := strings.IndexAny(u, "?#"); i >= 0 {
		u = u[:i]
	}
	m := fileURLRE.FindStringSubmatch(u)
	if m == nil {
		return "", "", "", "", fmt.Errorf("只支持 GitHub Release 附件地址：https://github.com/<用户>/<仓库>/releases/download/<标签>/<文件名>")
	}
	repo = "files/github.com/" + strings.ToLower(m[1]+"/"+m[2])
	tag = tagUnsafe.ReplaceAllString(m[3]+"__"+m[4], "-")
	if tag[0] == '.' || tag[0] == '-' {
		tag = "_" + tag[1:]
	}
	if len(tag) > 128 {
		sum := sha256.Sum256([]byte(u))
		tag = tag[:110] + "-" + hex.EncodeToString(sum[:])[:16]
	}
	return u, repo, tag, m[4], nil
}

var safePathRE = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]*(/[A-Za-z0-9_][A-Za-z0-9._-]*)*$`)

// SafeRelPath 判断清单里的文件路径能否安全地写到目标目录下（不能是绝对路径、不能含 ..）。
func SafeRelPath(p string) bool {
	if !safePathRE.MatchString(p) {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return false
		}
	}
	return true
}

// 同步请求的类别：决定交给哪个同步脚本（GitHub Issue 模板 / 私有化服务的任务类型）
const (
	KindImage = "image" // 容器镜像与 Ollama 模型
	KindHF    = "hf"    // HuggingFace 模型
	KindFile  = "file"  // GitHub Release 文件
)

// Classify 判断输入属于哪一类同步请求，并返回规范化后的写法（即 Issue 标题 / 任务输入）。
func Classify(in string) (kind, title string, err error) {
	s := strings.TrimSpace(in)
	low := strings.ToLower(s)
	switch {
	case strings.Contains(low, "github.com/") && strings.Contains(low, "/releases/download/"):
		u, _, _, _, err := File(s)
		return KindFile, u, err
	case strings.Contains(low, "huggingface.co/") || strings.HasPrefix(low, "hf.co/"):
		name, rev, err := HF(s)
		if rev != "main" {
			name += "@" + rev
		}
		return KindHF, "huggingface.co/" + name, err
	default:
		ref, err := Image(s)
		return KindImage, ref, err
	}
}
