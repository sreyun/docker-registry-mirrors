// Package registry 是一个只读的 OCI Registry 客户端：匿名获取 token、读取清单、下载 blob。
//
// 认证走标准的 Bearer challenge 流程（请求返回 401 时按 WWW-Authenticate 换 token），
// 因此不绑定华为云，阿里云 ACR、腾讯云 TCR、Harbor、Ollama 官方仓库等同样适用。
// 下载由 internal/download 负责：断点续传、大文件分段并行、只对临时错误重试。
package registry

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/sreyun/docker-registry-mirrors/internal/download"
)

// 常用的清单类型
const (
	MediaOCIManifest    = "application/vnd.oci.image.manifest.v1+json"
	MediaOCIIndex       = "application/vnd.oci.image.index.v1+json"
	MediaDockerManifest = "application/vnd.docker.distribution.manifest.v2+json"
	MediaDockerList     = "application/vnd.docker.distribution.manifest.list.v2+json"
)

// ErrNotFound 表示仓库或标签不存在（匿名访问不存在的仓库时，部分仓库返回 401 而不是 404，同样归为此类）。
var ErrNotFound = download.ErrNotFound

// Client 访问某个镜像仓库（例如 swr.cn-east-3.myhuaweicloud.com）。
type Client struct {
	Host      string // 仓库域名，可带端口
	Scheme    string // https（默认）或 http（内网 registry:2 等未启用 TLS 的仓库）
	Username  string // 可选：需要登录的仓库（Harbor 私有项目等）；为空时匿名访问
	Password  string
	HTTP      *http.Client
	UserAgent string

	mu     sync.Mutex
	tokens map[string]string // 仓库 → token
}

// New 创建客户端。
func New(host string) *Client {
	return &Client{
		Host:      host,
		Scheme:    "https",
		HTTP:      &http.Client{Transport: Transport()}, // 不设总超时：大文件可能下载很久
		UserAgent: "swr-mirror",
		tokens:    map[string]string{},
	}
}

// Transport 返回带响应头超时的 Transport，防止连接挂起。
func Transport() http.RoundTripper {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.ResponseHeaderTimeout = 60 * time.Second
	return t
}

// Descriptor 是清单中的一项（层或配置）。
type Descriptor struct {
	MediaType   string            `json:"mediaType"`
	Digest      string            `json:"digest"`
	Size        int64             `json:"size"`
	Annotations map[string]string `json:"annotations,omitempty"`
}

// Manifest 是 OCI / Docker v2 清单的通用子集。
type Manifest struct {
	MediaType    string            `json:"mediaType"`
	ArtifactType string            `json:"artifactType,omitempty"`
	Config       Descriptor        `json:"config"`
	Layers       []Descriptor      `json:"layers"`
	Annotations  map[string]string `json:"annotations,omitempty"`
}

var digestRE = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

// ValidDigest 判断是否为合法的 sha256 摘要。
func ValidDigest(d string) bool { return digestRE.MatchString(d) }

// FetchManifest 读取清单原文（临时错误会自动重试）。accept 为空时接受常见的清单类型。
func (c *Client) FetchManifest(repo, ref string, accept ...string) ([]byte, string, error) {
	if len(accept) == 0 {
		accept = []string{MediaOCIManifest, MediaDockerManifest, MediaOCIIndex, MediaDockerList}
	}
	var body []byte
	var ctype string
	err := download.Retry(context.Background(), func() error {
		resp, err := c.get(context.Background(), repo, fmt.Sprintf("/v2/%s/manifests/%s", repo, ref), http.Header{"Accept": {strings.Join(accept, ", ")}})
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		body, err = io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		ctype = resp.Header.Get("Content-Type")
		return err
	})
	return body, ctype, err
}

// GetManifest 读取并解析清单。
func (c *Client) GetManifest(repo, ref string, accept ...string) (*Manifest, []byte, error) {
	raw, _, err := c.FetchManifest(repo, ref, accept...)
	if err != nil {
		return nil, nil, err
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, nil, fmt.Errorf("解析清单失败：%w", err)
	}
	return &m, raw, nil
}

// BlobOpener 返回读取某个 blob 的 OpenFunc：每次调用都重新请求 blob 接口，
// 因此跳转到短时效预签名地址（如 SWR 约 1 分钟）的仓库也能分段、续传。
func (c *Client) BlobOpener(repo, digest string) download.OpenFunc {
	return func(ctx context.Context, start, end int64) (*http.Response, error) {
		hdr := http.Header{}
		if r := RangeHeader(start, end); r != "" {
			hdr.Set("Range", r)
		}
		return c.get(ctx, repo, fmt.Sprintf("/v2/%s/blobs/%s", repo, digest), hdr)
	}
}

// RangeHeader 生成 Range 请求头；请求整个文件时返回空串。
func RangeHeader(start, end int64) string {
	switch {
	case end >= 0:
		return fmt.Sprintf("bytes=%d-%d", start, end)
	case start > 0:
		return fmt.Sprintf("bytes=%d-", start)
	}
	return ""
}

// Download 把 blob 下载到 dst，按 sha256 校验；已存在且正确时返回 skipped=true。
func (c *Client) Download(ctx context.Context, repo string, d Descriptor, dst string, opt download.Options) (skipped bool, err error) {
	if !ValidDigest(d.Digest) {
		return false, fmt.Errorf("非法摘要：%q", d.Digest)
	}
	return download.File(ctx, dst, d.Size, d.Digest, c.BlobOpener(repo, d.Digest), opt)
}

// get 发起 GET；遇到 401 时按 challenge 换 token 后重试一次。
// 返回 200 / 206 的响应；不存在返回 ErrNotFound；其他状态返回 *download.HTTPError。
func (c *Client) get(ctx context.Context, repo, path string, hdr http.Header) (*http.Response, error) {
	return c.do(ctx, http.MethodGet, repo, path, hdr)
}

// Exists 用 HEAD 检查清单是否存在（不下载内容；Docker Hub 的 HEAD 请求不计入匿名拉取额度）。
func (c *Client) Exists(ctx context.Context, repo, ref string) error {
	accept := strings.Join([]string{MediaOCIManifest, MediaDockerManifest, MediaOCIIndex, MediaDockerList}, ", ")
	return download.Retry(ctx, func() error {
		resp, err := c.do(ctx, http.MethodHead, repo, fmt.Sprintf("/v2/%s/manifests/%s", repo, ref), http.Header{"Accept": {accept}})
		var he *download.HTTPError
		if errors.As(err, &he) && he.Status == http.StatusMethodNotAllowed { // 不支持 HEAD 的仓库改用 GET
			resp, err = c.do(ctx, http.MethodGet, repo, fmt.Sprintf("/v2/%s/manifests/%s", repo, ref), http.Header{"Accept": {accept}})
		}
		if err != nil {
			return err
		}
		resp.Body.Close()
		return nil
	})
}

// Tags 列出仓库的标签（只取第一页，最多 n 个）。
func (c *Client) Tags(ctx context.Context, repo string, n int) ([]string, error) {
	var tags []string
	err := download.Retry(ctx, func() error {
		resp, err := c.do(ctx, http.MethodGet, repo, fmt.Sprintf("/v2/%s/tags/list?n=%d", repo, n), nil)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		var body struct {
			Tags []string `json:"tags"`
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&body); err != nil {
			return err
		}
		tags = body.Tags
		return nil
	})
	return tags, err
}

// AllTags 按 Link 头翻页列出全部标签（最多 max 个）。
func (c *Client) AllTags(ctx context.Context, repo string, max int) ([]string, error) {
	var all []string
	path := fmt.Sprintf("/v2/%s/tags/list?n=1000", repo)
	for path != "" && len(all) < max {
		var page struct {
			Tags []string `json:"tags"`
		}
		var next string
		err := download.Retry(ctx, func() error {
			resp, err := c.do(ctx, http.MethodGet, repo, path, nil)
			if err != nil {
				return err
			}
			defer resp.Body.Close()
			next = nextLink(resp.Header.Get("Link"))
			return json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&page)
		})
		if err != nil {
			return all, err
		}
		all = append(all, page.Tags...)
		path = next
	}
	return all, nil
}

// Digest 用 HEAD 读取清单摘要（Docker-Content-Digest 头；不支持 HEAD 或没有返回摘要时下载清单计算）。
func (c *Client) Digest(ctx context.Context, repo, ref string) (string, error) {
	accept := http.Header{"Accept": {strings.Join([]string{MediaOCIManifest, MediaDockerManifest, MediaOCIIndex, MediaDockerList}, ", ")}}
	path := fmt.Sprintf("/v2/%s/manifests/%s", repo, ref)
	var digest string
	err := download.Retry(ctx, func() error {
		resp, err := c.do(ctx, http.MethodHead, repo, path, accept)
		var he *download.HTTPError
		if errors.As(err, &he) && he.Status == http.StatusMethodNotAllowed {
			resp, err = nil, nil
		}
		if err != nil {
			return err
		}
		if resp != nil {
			resp.Body.Close()
			if digest = resp.Header.Get("Docker-Content-Digest"); ValidDigest(digest) {
				return nil
			}
		}
		resp, err = c.do(ctx, http.MethodGet, repo, path, accept)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		if err != nil {
			return err
		}
		digest = fmt.Sprintf("sha256:%x", sha256.Sum256(b))
		return nil
	})
	return digest, err
}

// Delete 按摘要删除清单。仓库需要支持删除（registry:2 需开启 REGISTRY_STORAGE_DELETE_ENABLED，Harbor 支持）；
// 指向同一摘要的所有标签会一起删除。
func (c *Client) Delete(ctx context.Context, repo, digest string) error {
	if !ValidDigest(digest) {
		return fmt.Errorf("摘要不合法：%q", digest)
	}
	resp, err := c.do(ctx, http.MethodDelete, "repository:"+repo+":pull,push,delete", fmt.Sprintf("/v2/%s/manifests/%s", repo, digest), nil)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

// catalogScope 作为 do 的 repo 参数时表示列目录（/v2/_catalog），换 token 时使用对应的 scope。
const catalogScope = "registry:catalog:*"

// Catalog 列出仓库中的全部仓库名（/v2/_catalog，按 Link 头翻页，最多 max 个）。
// 华为云 SWR 等云服务不提供该接口，返回错误。
func (c *Client) Catalog(ctx context.Context, max int) ([]string, error) {
	var all []string
	path := "/v2/_catalog?n=1000"
	for path != "" && len(all) < max {
		var page struct {
			Repositories []string `json:"repositories"`
		}
		var next string
		err := download.Retry(ctx, func() error {
			resp, err := c.do(ctx, http.MethodGet, catalogScope, path, nil)
			if err != nil {
				return err
			}
			defer resp.Body.Close()
			next = nextLink(resp.Header.Get("Link"))
			return json.NewDecoder(io.LimitReader(resp.Body, 64<<20)).Decode(&page)
		})
		if err != nil {
			return all, err
		}
		all = append(all, page.Repositories...)
		path = next
	}
	return all, nil
}

// nextLink 解析 `</v2/_catalog?last=x&n=1000>; rel="next"`，只接受本仓库的相对路径。
func nextLink(h string) string {
	if h == "" || !strings.Contains(h, `rel="next"`) {
		return ""
	}
	i, j := strings.Index(h, "<"), strings.Index(h, ">")
	if i < 0 || j <= i+1 {
		return ""
	}
	p := h[i+1 : j]
	if u, err := url.Parse(p); err == nil && u.IsAbs() {
		p = u.RequestURI()
	}
	if !strings.HasPrefix(p, "/v2/") {
		return ""
	}
	return p
}

func (c *Client) do(ctx context.Context, method, repo, path string, hdr http.Header) (*http.Response, error) {
	for try := 0; try < 2; try++ {
		req, err := http.NewRequestWithContext(ctx, method, c.baseURL()+path, nil)
		if err != nil {
			return nil, err
		}
		for k, v := range hdr {
			req.Header[k] = v
		}
		req.Header.Set("User-Agent", c.UserAgent)
		if tok := c.token(repo); tok == basicToken {
			req.SetBasicAuth(c.Username, c.Password)
		} else if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		resp, err := c.HTTP.Do(req)
		if err != nil {
			return nil, err
		}
		switch {
		case resp.StatusCode >= 200 && resp.StatusCode < 300: // 200 / 206；删除返回 202
			return resp, nil
		case resp.StatusCode == http.StatusUnauthorized && try == 0:
			challenge := resp.Header.Get("WWW-Authenticate")
			resp.Body.Close()
			if err := c.authenticate(ctx, repo, challenge); err != nil {
				return nil, err
			}
			continue
		case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusUnauthorized:
			resp.Body.Close()
			return nil, ErrNotFound
		default:
			resp.Body.Close()
			return nil, download.NewHTTPError(resp)
		}
	}
	return nil, ErrNotFound
}

func (c *Client) baseURL() string {
	if c.Scheme == "http" {
		return "http://" + c.Host
	}
	return "https://" + c.Host
}

// basicToken 是 tokens 中的特殊值：该仓库使用 Basic 认证（直接带用户名密码，不换 token）
const basicToken = "basic:"

func (c *Client) token(repo string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.tokens[repo]
}

var challengeParam = regexp.MustCompile(`(\w+)="([^"]*)"`)

// authenticate 解析 `Bearer realm="...",service="...",scope="..."` 并换取 token（配置了用户名时带上凭据，否则匿名）。
// Basic 认证的仓库（部分内网仓库）在配置了用户名时直接带凭据访问。
func (c *Client) authenticate(ctx context.Context, repo, challenge string) error {
	if strings.HasPrefix(strings.ToLower(challenge), "basic") {
		if c.Username == "" {
			return ErrNotFound // 需要登录：对匿名用户而言与不存在无法区分
		}
		c.mu.Lock()
		c.tokens[repo] = basicToken
		c.mu.Unlock()
		return nil
	}
	if !strings.HasPrefix(strings.ToLower(challenge), "bearer ") {
		return fmt.Errorf("不支持的认证方式：%q", challenge)
	}
	params := map[string]string{}
	for _, m := range challengeParam.FindAllStringSubmatch(challenge, -1) {
		params[strings.ToLower(m[1])] = m[2]
	}
	realm, err := url.Parse(params["realm"])
	// 认证地址必须是 HTTPS；仓库本身走 HTTP 时（内网）才允许 HTTP 认证地址
	if err != nil || !(realm.Scheme == "https" || realm.Scheme == "http" && c.Scheme == "http") {
		return fmt.Errorf("认证地址无效：%q", params["realm"])
	}
	q := realm.Query()
	if s := params["service"]; s != "" {
		q.Set("service", s)
	}
	scope := "repository:" + repo + ":pull"
	if repo == catalogScope || strings.HasPrefix(repo, "repository:") { // 完整的 scope（列目录、删除）
		scope = repo
	}
	q.Set("scope", scope)
	realm.RawQuery = q.Encode()

	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, realm.String(), nil)
	req.Header.Set("User-Agent", c.UserAgent)
	if c.Username != "" {
		req.SetBasicAuth(c.Username, c.Password)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
		// 仓库不存在（或未公开）时，部分仓库（如华为云 SWR）在换 token 这一步就拒绝
		return ErrNotFound
	default:
		return download.NewHTTPError(resp)
	}
	var body struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return fmt.Errorf("解析 token 失败：%w", err)
	}
	tok := body.Token
	if tok == "" {
		tok = body.AccessToken
	}
	if tok == "" {
		return errors.New("认证服务没有返回 token")
	}
	c.mu.Lock()
	c.tokens[repo] = tok
	c.mu.Unlock()
	return nil
}
