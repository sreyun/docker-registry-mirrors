// Package huaweicloud 直接调用华为云 SWR 管理接口（AK/SK 签名，SDK-HMAC-SHA256），
// 取代此前从 OBS 下载、无法固定版本也无法校验的 hcloud 命令行：AK/SK 只交给本仓库源码编译的程序。
package huaweicloud

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/sreyun/docker-registry-mirrors/internal/download"
)

// Client 访问某个区域的 SWR 管理接口。
type Client struct {
	AK, SK   string
	Endpoint string // 如 https://swr-api.cn-east-3.myhuaweicloud.com
	HTTP     *http.Client
	now      func() time.Time
}

var regionRE = regexp.MustCompile(`^swr\.([a-z0-9-]+)\.myhuaweicloud\.com$`)

// RegionOf 从镜像仓库地址（swr.cn-east-3.myhuaweicloud.com）解析区域。
func RegionOf(registry string) (string, error) {
	m := regionRE.FindStringSubmatch(registry)
	if m == nil {
		return "", fmt.Errorf("不是华为云 SWR 地址：%q", registry)
	}
	return m[1], nil
}

// New 创建客户端；registry 为镜像仓库地址，用于确定区域。
func New(ak, sk, registry string) (*Client, error) {
	if ak == "" || sk == "" {
		return nil, fmt.Errorf("缺少华为云 AK / SK")
	}
	region, err := RegionOf(registry)
	if err != nil {
		return nil, err
	}
	return &Client{AK: ak, SK: sk, Endpoint: "https://swr-api." + region + ".myhuaweicloud.com",
		HTTP: &http.Client{Timeout: 60 * time.Second}, now: time.Now}, nil
}

// RepoPath 把仓库名中的 / 换成 $（SWR 管理接口的约定），再按路径段编码（$ → %24）。
func RepoPath(repo string) string { return escape(strings.ReplaceAll(repo, "/", "$")) }

// Repo 是 ListReposDetails 返回的一项（只取用到的字段）。
type Repo struct {
	Name        string   `json:"name"`
	Tags        []string `json:"tags"`
	IsPublic    bool     `json:"is_public"`
	NumDownload int64    `json:"num_download"`
	Size        int64    `json:"size"`
	Updated     string   `json:"updated"`
}

// Tag 是 ListRepositoryTags 返回的一项。
type Tag struct {
	Tag     string `json:"Tag"`
	Size    int64  `json:"size"`
	Updated string `json:"updated"`
	Digest  string `json:"digest"`
}

// SetPublic 把命名空间下的仓库设为公开。
func (c *Client) SetPublic(ctx context.Context, namespace, repo string) error {
	body, _ := json.Marshal(map[string]any{"is_public": true})
	_, err := c.do(ctx, http.MethodPatch, fmt.Sprintf("/v2/manage/namespaces/%s/repos/%s", escape(namespace), RepoPath(repo)), nil, body)
	return err
}

// ListRepos 列出命名空间下的全部仓库（自动翻页）。
func (c *Client) ListRepos(ctx context.Context, namespace string) ([]Repo, error) {
	var all []Repo
	for offset := 0; ; offset += 100 {
		q := url.Values{"namespace": {namespace}, "limit": {"100"}, "offset": {strconv.Itoa(offset)}}
		raw, err := c.do(ctx, http.MethodGet, "/v2/manage/repos", q, nil)
		if err != nil {
			return nil, err
		}
		var page []Repo
		if err := json.Unmarshal(raw, &page); err != nil {
			return nil, fmt.Errorf("解析仓库列表失败：%w", err)
		}
		all = append(all, page...)
		if len(page) < 100 {
			return all, nil
		}
	}
}

// ListTags 列出仓库的全部标签（自动翻页）。
func (c *Client) ListTags(ctx context.Context, namespace, repo string) ([]Tag, error) {
	var all []Tag
	for offset := 0; ; offset += 100 {
		q := url.Values{"limit": {"100"}, "offset": {strconv.Itoa(offset)}}
		raw, err := c.do(ctx, http.MethodGet, fmt.Sprintf("/v2/manage/namespaces/%s/repos/%s/tags", escape(namespace), RepoPath(repo)), q, nil)
		if err != nil {
			return nil, err
		}
		var page []Tag
		if err := json.Unmarshal(raw, &page); err != nil {
			return nil, fmt.Errorf("解析标签列表失败：%w", err)
		}
		all = append(all, page...)
		if len(page) < 100 {
			return all, nil
		}
	}
}

// DeleteTag 删除仓库的一个标签。
func (c *Client) DeleteTag(ctx context.Context, namespace, repo, tag string) error {
	_, err := c.do(ctx, http.MethodDelete, fmt.Sprintf("/v2/manage/namespaces/%s/repos/%s/tags/%s", escape(namespace), RepoPath(repo), escape(tag)), nil, nil)
	return err
}

// APIError 是管理接口返回的错误。
type APIError struct {
	Status int
	Body   string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("SWR 接口返回 HTTP %d：%s", e.Status, e.Body)
}

func (c *Client) do(ctx context.Context, method, path string, query url.Values, body []byte) ([]byte, error) {
	var out []byte
	err := download.Retry(ctx, func() error {
		req, err := c.newSignedRequest(ctx, method, path, query, body)
		if err != nil {
			return err
		}
		resp, err := c.HTTP.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		out, err = io.ReadAll(io.LimitReader(resp.Body, 64<<20))
		if err != nil {
			return err
		}
		if resp.StatusCode/100 != 2 {
			if resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests {
				return download.NewHTTPError(resp)
			}
			return &APIError{Status: resp.StatusCode, Body: strings.TrimSpace(string(out))}
		}
		return nil
	})
	return out, err
}

const (
	signAlgorithm  = "SDK-HMAC-SHA256"
	dateFormat     = "20060102T150405Z"
	headerSdkDate  = "X-Sdk-Date"
	emptyBodyHash  = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	contentTypeVal = "application/json;charset=UTF-8"
)

// newSignedRequest 构造带 AK/SK 签名的请求（华为云 APIG 签名规范 SDK-HMAC-SHA256）。
func (c *Client) newSignedRequest(ctx context.Context, method, path string, query url.Values, body []byte) (*http.Request, error) {
	u, err := url.Parse(c.Endpoint)
	if err != nil {
		return nil, err
	}
	// 用 Opaque 保证发送的路径与参与签名的路径逐字节一致（$ 编码为 %24）
	u.Opaque = "//" + u.Host + path
	u.RawQuery = canonicalQuery(query)
	req, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", contentTypeVal)
	req.Header.Set(headerSdkDate, c.now().UTC().Format(dateFormat))
	req.Header.Set("Authorization", c.authorization(method, u.Host, path, query, req.Header, body))
	return req, nil
}

func (c *Client) authorization(method, host, path string, query url.Values, hdr http.Header, body []byte) string {
	signed := []string{"content-type", "host", "x-sdk-date"}
	values := map[string]string{"content-type": hdr.Get("Content-Type"), "host": host, "x-sdk-date": hdr.Get(headerSdkDate)}
	var canonHeaders strings.Builder
	for _, k := range signed {
		canonHeaders.WriteString(k + ":" + strings.TrimSpace(values[k]) + "\n")
	}
	bodyHash := emptyBodyHash
	if len(body) > 0 {
		sum := sha256.Sum256(body)
		bodyHash = hex.EncodeToString(sum[:])
	}
	canonicalRequest := strings.Join([]string{
		method,
		canonicalURI(path),
		canonicalQuery(query),
		canonHeaders.String(),
		strings.Join(signed, ";"),
		bodyHash,
	}, "\n")
	sum := sha256.Sum256([]byte(canonicalRequest))
	stringToSign := signAlgorithm + "\n" + hdr.Get(headerSdkDate) + "\n" + hex.EncodeToString(sum[:])
	mac := hmac.New(sha256.New, []byte(c.SK))
	mac.Write([]byte(stringToSign))
	return fmt.Sprintf("%s Access=%s, SignedHeaders=%s, Signature=%s", signAlgorithm, c.AK, strings.Join(signed, ";"), hex.EncodeToString(mac.Sum(nil)))
}

// canonicalURI：路径（各段已编码）末尾补 /，与华为云签名 SDK 一致。
func canonicalURI(path string) string {
	if !strings.HasSuffix(path, "/") {
		path += "/"
	}
	return path
}

// canonicalQuery：参数按名称排序，名称与值按 RFC 3986 编码。
func canonicalQuery(q url.Values) string {
	if len(q) == 0 {
		return ""
	}
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		vs := append([]string(nil), q[k]...)
		sort.Strings(vs)
		for _, v := range vs {
			parts = append(parts, escape(k)+"="+escape(v))
		}
	}
	return strings.Join(parts, "&")
}

// escape 按 RFC 3986 编码：只保留字母、数字与 -_.~。
func escape(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ('A' <= ch && ch <= 'Z') || ('a' <= ch && ch <= 'z') || ('0' <= ch && ch <= '9') || ch == '-' || ch == '_' || ch == '.' || ch == '~' {
			b.WriteByte(ch)
		} else {
			fmt.Fprintf(&b, "%%%02X", ch)
		}
	}
	return b.String()
}
