// Package upstream 在提交同步前检查上游的镜像 / 文件 / 模型是否存在，写错时给出纠正建议。
//
// 同步失败最常见的原因是名字写错（Docker Hub 非官方镜像漏写用户名、标签不存在等），
// 在同步工作流的校验阶段和 swr-mirror request 中都会先做这个检查。
// 网络异常导致无法判断时返回 Unknown，调用方不应因此拦截请求。
package upstream

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/sreyun/docker-registry-mirrors/internal/download"
	"github.com/sreyun/docker-registry-mirrors/internal/hfsource"
	"github.com/sreyun/docker-registry-mirrors/internal/names"
	"github.com/sreyun/docker-registry-mirrors/internal/registry"
)

// Result 是一次检查的结论。
type Result struct {
	OK          bool     // 上游存在
	Unknown     bool     // 无法判断（网络问题等）
	Reason      string   // 不存在 / 无法判断时的原因
	Suggestions []string // 可能想要的名字（可直接用于同步）
}

// Endpoints 可在测试中替换。
var (
	DockerHubSearch = "https://hub.docker.com/v2/search/repositories/"
	GitHubAPI       = "https://api.github.com"
	HFEndpoint      = "https://huggingface.co"
	HTTP            = &http.Client{Transport: registry.Transport(), Timeout: 30 * time.Second}
	// RegistryClient 为某个仓库域名创建客户端，测试中可替换。
	RegistryClient = func(host string) *registry.Client { return registry.New(host) }
)

const maxSuggestions = 5

// RegistryHost 把镜像名里的域名换成实际的 Registry 地址（docker.io → registry-1.docker.io）。
// 设置了 DOCKERHUB_MIRROR 时 Docker Hub 改走镜像源（访问不了 Docker Hub 的内网环境）；
// 订阅需要读取标签列表，部分镜像源关闭了这个接口。
func RegistryHost(host string) string {
	if host == "docker.io" {
		if m := DockerHubMirror(); m != "" && !strings.Contains(m, "/") {
			return m
		}
		return "registry-1.docker.io"
	}
	return host
}

// DockerHubMirror 返回 DOCKERHUB_MIRROR 配置的镜像源（去掉协议与结尾的 /）。
func DockerHubMirror() string {
	m := strings.TrimSpace(os.Getenv("DOCKERHUB_MIRROR"))
	m = strings.TrimPrefix(strings.TrimPrefix(m, "https://"), "http://")
	return strings.TrimSuffix(m, "/")
}

// CheckImage 检查规范化后的镜像引用（也适用于 registry.ollama.ai 的 Ollama 模型）。
func CheckImage(ctx context.Context, ref string) Result {
	repoRef, tag := names.SplitRef(ref)
	host, path, _ := strings.Cut(repoRef, "/")
	c := RegistryClient(RegistryHost(host))
	err := c.Exists(ctx, path, tag)
	if err == nil {
		return Result{OK: true}
	}
	if !errors.Is(err, registry.ErrNotFound) {
		return Result{Unknown: true, Reason: "无法访问上游仓库：" + err.Error()}
	}

	// 区分"标签不存在"与"镜像不存在"
	if tags, terr := c.Tags(ctx, path, 1000); terr == nil && len(tags) > 0 {
		r := Result{Reason: fmt.Sprintf("标签 %s 不存在", tag)}
		for _, t := range Similar(tag, tags, maxSuggestions) {
			r.Suggestions = append(r.Suggestions, repoRef+":"+t)
		}
		return r
	}
	if host == names.OllamaHost {
		return Result{Reason: "Ollama 模型或标签不存在，请到 ollama.com 确认名称与标签"}
	}
	r := Result{Reason: "镜像不存在，或是私有镜像（需要登录才能拉取的镜像无法同步）"}
	if host == "docker.io" {
		if strings.HasPrefix(path, "library/") {
			r.Reason = fmt.Sprintf("Docker Hub 上没有官方镜像 %s；非官方镜像要写成「用户名/镜像名」", strings.TrimPrefix(path, "library/"))
		}
		for _, name := range hubSearch(ctx, path[strings.LastIndex(path, "/")+1:]) {
			r.Suggestions = append(r.Suggestions, "docker.io/"+name+":"+tag)
		}
	}
	return r
}

// hubSearch 用 Docker Hub 搜索同名镜像，按下载量排序返回「用户名/镜像名」。
func hubSearch(ctx context.Context, query string) []string {
	var body struct {
		Results []struct {
			RepoName   string `json:"repo_name"`
			IsOfficial bool   `json:"is_official"`
		} `json:"results"`
	}
	if getJSON(ctx, DockerHubSearch+"?"+url.Values{"query": {query}, "page_size": {"10"}}.Encode(), nil, &body) != nil {
		return nil
	}
	var out []string
	for _, r := range body.Results {
		name := r.RepoName
		if !strings.Contains(name, "/") {
			name = "library/" + name
		}
		// 只保留镜像名与查询一致的结果（搜索是模糊匹配）
		if strings.EqualFold(name[strings.LastIndex(name, "/")+1:], query) {
			out = append(out, name)
		}
		if len(out) == maxSuggestions {
			break
		}
	}
	return out
}

// CheckFile 检查 GitHub Release 附件地址；不存在时列出同一 Release 中名字相近的文件。
func CheckFile(ctx context.Context, fileURL string) Result {
	u, _, _, filename, err := names.File(fileURL)
	if err != nil {
		return Result{Reason: err.Error()}
	}
	switch code := head(ctx, u); {
	case code == http.StatusOK:
		return Result{OK: true}
	case code != http.StatusNotFound:
		return Result{Unknown: true, Reason: fmt.Sprintf("无法确认文件是否存在（HTTP %d）", code)}
	}
	// .../<owner>/<repo>/releases/download/<tag>/<file>
	parts := strings.Split(strings.TrimPrefix(u, "https://github.com/"), "/")
	owner, repo, rawTag := parts[0], parts[1], parts[4]
	tag, _ := url.PathUnescape(rawTag)
	hdr := http.Header{}
	if tok := os.Getenv("GITHUB_TOKEN"); tok != "" {
		hdr.Set("Authorization", "Bearer "+tok)
	} else if tok := os.Getenv("GH_TOKEN"); tok != "" {
		hdr.Set("Authorization", "Bearer "+tok)
	}
	var rel struct {
		Assets []struct {
			Name string `json:"name"`
		} `json:"assets"`
	}
	err = getJSON(ctx, fmt.Sprintf("%s/repos/%s/%s/releases/tags/%s", GitHubAPI, owner, repo, url.PathEscape(tag)), hdr, &rel)
	if errors.Is(err, download.ErrNotFound) {
		r := Result{Reason: fmt.Sprintf("Release 标签 %s 不存在（或仓库不存在）", tag)}
		var list []struct {
			TagName string `json:"tag_name"`
		}
		if getJSON(ctx, fmt.Sprintf("%s/repos/%s/%s/releases?per_page=100", GitHubAPI, owner, repo), hdr, &list) == nil {
			var tags []string
			for _, l := range list {
				tags = append(tags, l.TagName)
			}
			for _, t := range Similar(tag, tags, maxSuggestions) {
				r.Suggestions = append(r.Suggestions, fmt.Sprintf("https://github.com/%s/%s/releases/download/%s/%s", owner, repo, url.PathEscape(t), filename))
			}
		}
		return r
	}
	if err != nil {
		return Result{Unknown: true, Reason: "无法查询 Release：" + err.Error()}
	}
	r := Result{Reason: fmt.Sprintf("Release %s 中没有文件 %s", tag, filename)}
	var assets []string
	for _, a := range rel.Assets {
		assets = append(assets, a.Name)
	}
	for _, a := range Similar(filename, assets, maxSuggestions) {
		r.Suggestions = append(r.Suggestions, fmt.Sprintf("https://github.com/%s/%s/releases/download/%s/%s", owner, repo, rawTag, a))
	}
	return r
}

// CheckHF 检查 HuggingFace 模型；不存在时搜索名字相近的模型。
func CheckHF(ctx context.Context, name, rev string) Result {
	_, err := hfsource.FromHF(ctx, HFEndpoint, os.Getenv("HF_TOKEN"), name, rev)
	if err == nil {
		return Result{OK: true}
	}
	var he *download.HTTPError
	notFound := errors.Is(err, download.ErrNotFound) || errors.Is(err, hfsource.ErrGated)
	if !notFound || errors.As(err, &he) {
		return Result{Unknown: true, Reason: "无法访问 HuggingFace：" + err.Error()}
	}
	if strings.Contains(err.Error(), "HF_TOKEN") { // API 明确返回 gated：模型存在但无法匿名同步，不必给建议
		return Result{Reason: err.Error()}
	}
	r := Result{Reason: "模型不存在，或是私有 / 受限模型（版本 " + rev + "）"}
	var models []struct {
		ID string `json:"id"`
	}
	query := name[strings.Index(name, "/")+1:]
	if getJSON(ctx, HFEndpoint+"/api/models?"+url.Values{"search": {query}, "limit": {"20"}, "sort": {"downloads"}}.Encode(), nil, &models) == nil {
		var ids []string
		for _, m := range models {
			ids = append(ids, m.ID)
		}
		for _, id := range Similar(name, ids, maxSuggestions) {
			r.Suggestions = append(r.Suggestions, "huggingface.co/"+id)
		}
	}
	return r
}

func head(ctx context.Context, u string) int {
	var code int
	_ = download.Retry(ctx, func() error {
		req, err := http.NewRequestWithContext(ctx, http.MethodHead, u, nil)
		if err != nil {
			return err
		}
		req.Header.Set("User-Agent", "swr-mirror")
		resp, err := HTTP.Do(req)
		if err != nil {
			code = 0
			return err
		}
		resp.Body.Close()
		code = resp.StatusCode
		if code >= 500 || code == http.StatusTooManyRequests {
			return download.NewHTTPError(resp)
		}
		return nil
	})
	return code
}

func getJSON(ctx context.Context, u string, hdr http.Header, v any) error {
	return download.Retry(ctx, func() error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return err
		}
		for k, vs := range hdr {
			req.Header[k] = vs
		}
		req.Header.Set("User-Agent", "swr-mirror")
		resp, err := HTTP.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusNotFound {
			return download.ErrNotFound
		}
		if resp.StatusCode != http.StatusOK {
			return download.NewHTTPError(resp)
		}
		return json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(v)
	})
}

// Similar 从候选中挑出与 want 最接近的若干个（编辑距离小，或互相包含），按接近程度排序。
func Similar(want string, candidates []string, n int) []string {
	type scored struct {
		s     string
		score int // 综合得分（前缀 / 包含关系有加成）
		dist  int // 原始编辑距离，得分相同时用来排序
	}
	w := strings.ToLower(want)
	limit := len(w)/3 + 2
	var list []scored
	seen := map[string]bool{}
	for _, c := range candidates {
		if c == want || seen[c] {
			continue
		}
		seen[c] = true
		lc := strings.ToLower(c)
		d := levenshtein(w, lc)
		dist := d
		switch {
		case lc == w:
			d = 0 // 只差大小写
		case strings.HasPrefix(lc, w) || strings.HasPrefix(w, lc):
			d = min(d, 1+abs(len(lc)-len(w))/4)
		case strings.Contains(lc, w) || strings.Contains(w, lc):
			d = min(d, 2+abs(len(lc)-len(w))/4)
		}
		if d <= limit {
			list = append(list, scored{c, d, dist})
		}
	}
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].score != list[j].score {
			return list[i].score < list[j].score
		}
		if list[i].dist != list[j].dist {
			return list[i].dist < list[j].dist
		}
		return list[i].s < list[j].s
	})
	var out []string
	for i := 0; i < len(list) && i < n; i++ {
		out = append(out, list[i].s)
	}
	return out
}

func levenshtein(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(rb)]
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}
