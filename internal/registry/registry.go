// Package registry 是一个只读的 OCI Registry 客户端：匿名获取 token、读取清单、断点续传下载 blob。
//
// 认证走标准的 Bearer challenge 流程（请求返回 401 时按 WWW-Authenticate 换 token），
// 因此不绑定华为云，阿里云 ACR、腾讯云 TCR、Harbor 等同样适用。
package registry

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// 常用的清单类型
const (
	MediaOCIManifest    = "application/vnd.oci.image.manifest.v1+json"
	MediaOCIIndex       = "application/vnd.oci.image.index.v1+json"
	MediaDockerManifest = "application/vnd.docker.distribution.manifest.v2+json"
	MediaDockerList     = "application/vnd.docker.distribution.manifest.list.v2+json"
)

// ErrNotFound 表示仓库或标签不存在（匿名访问不存在的仓库时，部分仓库返回 401 而不是 404，同样归为此类）。
var ErrNotFound = errors.New("not found")

// Client 访问某个镜像仓库（例如 swr.cn-east-3.myhuaweicloud.com）。
type Client struct {
	Host      string // 仓库域名，可带端口
	HTTP      *http.Client
	UserAgent string

	mu     sync.Mutex
	tokens map[string]string // 仓库 → token
}

// New 创建客户端。
func New(host string) *Client {
	return &Client{
		Host:      host,
		HTTP:      &http.Client{Transport: transport()}, // 不设总超时：大文件可能下载很久
		UserAgent: "swr-mirror",
		tokens:    map[string]string{},
	}
}

func transport() http.RoundTripper {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.ResponseHeaderTimeout = 60 * time.Second // 防止连接挂起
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

// FetchManifest 读取清单原文。accept 为空时接受常见的清单类型。
func (c *Client) FetchManifest(repo, ref string, accept ...string) ([]byte, string, error) {
	if len(accept) == 0 {
		accept = []string{MediaOCIManifest, MediaDockerManifest, MediaOCIIndex, MediaDockerList}
	}
	resp, err := c.get(repo, fmt.Sprintf("/v2/%s/manifests/%s", repo, ref), http.Header{"Accept": {strings.Join(accept, ", ")}})
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, "", err
	}
	return body, resp.Header.Get("Content-Type"), nil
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

// Download 把 blob 下载到 dst：先写 dst.partial，支持断点续传，校验 sha256 后改名。
// dst 已存在且大小、摘要都正确时直接跳过并返回 skipped=true。onBytes 用于汇报进度（可为 nil）。
func (c *Client) Download(repo string, d Descriptor, dst string, onBytes func(int64)) (skipped bool, err error) {
	if !ValidDigest(d.Digest) {
		return false, fmt.Errorf("非法摘要：%q", d.Digest)
	}
	want := strings.TrimPrefix(d.Digest, "sha256:")
	if st, err := os.Stat(dst); err == nil && (d.Size == 0 || st.Size() == d.Size) {
		if got, err := fileSHA256(dst); err == nil && got == want {
			if onBytes != nil {
				onBytes(st.Size())
			}
			return true, nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return false, err
	}
	part := dst + ".partial"

	for attempt := 1; ; attempt++ {
		err = c.downloadOnce(repo, d, part, onBytes)
		if err == nil || attempt >= 5 || errors.Is(err, errDigestMismatch) || errors.Is(err, ErrNotFound) {
			break
		}
		time.Sleep(time.Duration(attempt) * 2 * time.Second)
	}
	if err != nil {
		return false, err
	}
	if err := os.Rename(part, dst); err != nil {
		// Windows 上目标已存在时 Rename 会失败
		_ = os.Remove(dst)
		if err := os.Rename(part, dst); err != nil {
			return false, err
		}
	}
	return false, nil
}

var errDigestMismatch = errors.New("sha256 校验失败")

func (c *Client) downloadOnce(repo string, d Descriptor, part string, onBytes func(int64)) error {
	h := sha256.New()
	var have int64
	if f, err := os.Open(part); err == nil { // 续传：先把已下载部分计入哈希
		n, err := io.Copy(h, f)
		f.Close()
		if err != nil {
			return err
		}
		have = n
		if d.Size > 0 && have > d.Size {
			_ = os.Remove(part)
			h.Reset()
			have = 0
		}
	}
	if onBytes != nil && have > 0 {
		onBytes(have)
	}
	hdr := http.Header{}
	if have > 0 && (d.Size == 0 || have < d.Size) {
		hdr.Set("Range", fmt.Sprintf("bytes=%d-", have))
	}
	if d.Size == 0 || have < d.Size {
		resp, err := c.get(repo, fmt.Sprintf("/v2/%s/blobs/%s", repo, d.Digest), hdr)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		flag := os.O_CREATE | os.O_WRONLY | os.O_APPEND
		if resp.StatusCode != http.StatusPartialContent { // 服务端不支持 Range：从头开始
			flag = os.O_CREATE | os.O_WRONLY | os.O_TRUNC
			if onBytes != nil && have > 0 {
				onBytes(-have)
			}
			h.Reset()
			have = 0
		}
		f, err := os.OpenFile(part, flag, 0o644)
		if err != nil {
			return err
		}
		w := io.MultiWriter(f, h, progressWriter(onBytes))
		_, copyErr := io.Copy(w, resp.Body)
		if err := f.Close(); copyErr == nil {
			copyErr = err
		}
		if copyErr != nil {
			return copyErr
		}
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != strings.TrimPrefix(d.Digest, "sha256:") {
		_ = os.Remove(part)
		return fmt.Errorf("%w：%s", errDigestMismatch, filepath.Base(strings.TrimSuffix(part, ".partial")))
	}
	return nil
}

type progressWriter func(int64)

func (p progressWriter) Write(b []byte) (int, error) {
	if p != nil {
		p(int64(len(b)))
	}
	return len(b), nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// get 发起 GET；遇到 401 时按 challenge 换 token 后重试一次。
func (c *Client) get(repo, path string, hdr http.Header) (*http.Response, error) {
	for try := 0; try < 2; try++ {
		req, err := http.NewRequest(http.MethodGet, "https://"+c.Host+path, nil)
		if err != nil {
			return nil, err
		}
		for k, v := range hdr {
			req.Header[k] = v
		}
		req.Header.Set("User-Agent", c.UserAgent)
		if tok := c.token(repo); tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		resp, err := c.HTTP.Do(req)
		if err != nil {
			return nil, err
		}
		switch {
		case resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusPartialContent:
			return resp, nil
		case resp.StatusCode == http.StatusUnauthorized && try == 0:
			challenge := resp.Header.Get("WWW-Authenticate")
			resp.Body.Close()
			if err := c.authenticate(repo, challenge); err != nil {
				return nil, err
			}
			continue
		case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusUnauthorized:
			resp.Body.Close()
			return nil, ErrNotFound
		default:
			msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
			resp.Body.Close()
			return nil, fmt.Errorf("%s %s：HTTP %d %s", req.Method, path, resp.StatusCode, strings.TrimSpace(string(msg)))
		}
	}
	return nil, ErrNotFound
}

func (c *Client) token(repo string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.tokens[repo]
}

var challengeParam = regexp.MustCompile(`(\w+)="([^"]*)"`)

// authenticate 解析 `Bearer realm="...",service="...",scope="..."` 并匿名换取 token。
func (c *Client) authenticate(repo, challenge string) error {
	if !strings.HasPrefix(strings.ToLower(challenge), "bearer ") {
		return fmt.Errorf("不支持的认证方式：%q", challenge)
	}
	params := map[string]string{}
	for _, m := range challengeParam.FindAllStringSubmatch(challenge, -1) {
		params[strings.ToLower(m[1])] = m[2]
	}
	realm, err := url.Parse(params["realm"])
	if err != nil || realm.Scheme != "https" {
		return fmt.Errorf("认证地址无效：%q", params["realm"])
	}
	q := realm.Query()
	if s := params["service"]; s != "" {
		q.Set("service", s)
	}
	q.Set("scope", "repository:"+repo+":pull")
	realm.RawQuery = q.Encode()

	req, _ := http.NewRequest(http.MethodGet, realm.String(), nil)
	req.Header.Set("User-Agent", c.UserAgent)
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
		return fmt.Errorf("获取匿名 token 失败：HTTP %d", resp.StatusCode)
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
