// Package hfsource 列出 HuggingFace 模型的文件，统一三个来源：
// 华为云 SWR 上同步好的副本、ModelScope（魔搭）、HuggingFace（默认经 hf-mirror.com）。
// swr-mirror hf 按 SWR → ModelScope → HuggingFace 的顺序尝试（参考 sreyun/dlmodel 的多源回退）。
package hfsource

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/sreyun/docker-registry-mirrors/internal/download"
	"github.com/sreyun/docker-registry-mirrors/internal/modelpack"
	"github.com/sreyun/docker-registry-mirrors/internal/names"
	"github.com/sreyun/docker-registry-mirrors/internal/registry"
)

// File 是待下载的一个文件。SHA256 为空表示来源未提供（只校验大小）。
type File struct {
	Path   string
	Size   int64
	SHA256 string
	Open   download.OpenFunc
}

// Plan 是从某个来源下载一个模型版本所需的全部文件。
type Plan struct {
	Source string // 展示用名称
	Commit string // 提交 / 版本标识（可能为空）
	// Licenses 是模型卡中声明的许可证（仅 HuggingFace 来源提供）
	Licenses []string
	Files    []File
}

// ErrGated 表示模型需要授权（gated）或是私有模型。
var ErrGated = errors.New("无法访问")

var sha40 = regexp.MustCompile(`^[a-f0-9]{40}$`)

// FromSWR 读取镜像仓库中同步好的模型清单。
// repo 是仓库中的完整仓库名（<命名空间>/models/huggingface.co/<组织>/<模型>，flat 布局时压平）。
func FromSWR(c *registry.Client, repo, rev string) (*Plan, error) {
	m, _, err := c.GetManifest(repo, rev, registry.MediaOCIManifest)
	if err != nil {
		return nil, err
	}
	p := &Plan{Source: "镜像仓库 " + c.Host, Commit: m.Annotations["org.opencontainers.image.revision"]}
	for _, l := range m.Layers {
		path := modelpack.FilePath(l.Annotations) // ModelPack 的 org.cncf.model.filepath，旧格式回退到 OCI 标题注解
		if !names.SafeRelPath(path) || !registry.ValidDigest(l.Digest) {
			return nil, fmt.Errorf("清单里有不安全的文件路径或摘要：%q", path)
		}
		p.Files = append(p.Files, File{Path: path, Size: l.Size, SHA256: l.Digest[7:], Open: c.BlobOpener(repo, l.Digest)})
	}
	return p, nil
}

// HTTP 是访问 ModelScope / HuggingFace 用的客户端。
var HTTP = &http.Client{Transport: registry.Transport()}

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
		switch {
		case resp.StatusCode == http.StatusNotFound:
			return download.ErrNotFound
		case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
			// HuggingFace 对不存在的仓库也返回 401（不暴露私有仓库是否存在），无法区分
			return fmt.Errorf("%w：不存在，或是私有 / 受限模型", ErrGated)
		case resp.StatusCode != http.StatusOK:
			return download.NewHTTPError(resp)
		}
		return json.NewDecoder(io.LimitReader(resp.Body, 64<<20)).Decode(v)
	})
}

// opener 返回按 URL 请求字节范围的 OpenFunc（自动跟随跳转；跨域跳转时 Go 会去掉 Authorization）。
func opener(u string, hdr http.Header) download.OpenFunc {
	return func(ctx context.Context, start, end int64) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		for k, vs := range hdr {
			req.Header[k] = vs
		}
		req.Header.Set("User-Agent", "swr-mirror")
		if r := registry.RangeHeader(start, end); r != "" {
			req.Header.Set("Range", r)
		}
		resp, err := HTTP.Do(req)
		if err != nil {
			return nil, err
		}
		switch resp.StatusCode {
		case http.StatusOK, http.StatusPartialContent:
			return resp, nil
		case http.StatusNotFound:
			resp.Body.Close()
			return nil, download.ErrNotFound
		default:
			resp.Body.Close()
			return nil, download.NewHTTPError(resp)
		}
	}
}

// ModelScopeEndpoint 是魔搭的地址。
var ModelScopeEndpoint = "https://modelscope.cn"

// FromModelScope 列出魔搭上同名模型的文件（多数热门模型与 HuggingFace 同名）。
// HuggingFace 的 main 对应魔搭的 master；指定了提交 sha 时两边无法对应，返回 ErrNotFound。
func FromModelScope(ctx context.Context, name, rev string) (*Plan, error) {
	if sha40.MatchString(rev) {
		return nil, download.ErrNotFound
	}
	if rev == "main" {
		rev = "master"
	}
	q := url.Values{"Revision": {rev}, "Recursive": {"true"}}
	var body struct {
		Code int `json:"Code"`
		Data struct {
			Files []struct {
				Path     string `json:"Path"`
				Type     string `json:"Type"`
				Size     int64  `json:"Size"`
				Sha256   string `json:"Sha256"`
				Revision string `json:"Revision"`
			} `json:"Files"`
		} `json:"Data"`
	}
	if err := getJSON(ctx, ModelScopeEndpoint+"/api/v1/models/"+name+"/repo/files?"+q.Encode(), nil, &body); err != nil {
		return nil, err
	}
	p := &Plan{Source: "ModelScope", Commit: rev}
	for _, f := range body.Data.Files {
		if f.Type != "blob" || f.Path == ".gitattributes" {
			continue
		}
		if !names.SafeRelPath(f.Path) {
			return nil, fmt.Errorf("魔搭返回了不安全的文件路径：%q", f.Path)
		}
		dl := ModelScopeEndpoint + "/api/v1/models/" + name + "/repo?" + url.Values{"Revision": {rev}, "FilePath": {f.Path}}.Encode()
		p.Files = append(p.Files, File{Path: f.Path, Size: f.Size, SHA256: validSHA(f.Sha256), Open: opener(dl, nil)})
	}
	if len(p.Files) == 0 {
		return nil, download.ErrNotFound
	}
	return p, nil
}

// FromHF 通过 HuggingFace API（默认 hf-mirror.com）列出文件；token 用于访问受限模型（可为空）。
func FromHF(ctx context.Context, endpoint, token, name, rev string) (*Plan, error) {
	endpoint = strings.TrimSuffix(endpoint, "/")
	hdr := http.Header{}
	if token != "" {
		hdr.Set("Authorization", "Bearer "+token)
	}
	var info struct {
		SHA      string `json:"sha"`
		Private  bool   `json:"private"`
		Gated    any    `json:"gated"` // false 或 "auto" / "manual"
		CardData struct {
			License any `json:"license"` // 字符串或字符串数组
		} `json:"cardData"`
		Siblings []struct {
			RFilename string `json:"rfilename"`
			Size      int64  `json:"size"`
			LFS       *struct {
				SHA256 string `json:"sha256"`
				Size   int64  `json:"size"`
			} `json:"lfs"`
		} `json:"siblings"`
	}
	if err := getJSON(ctx, endpoint+"/api/models/"+name+"/revision/"+url.PathEscape(rev)+"?blobs=true", hdr, &info); err != nil {
		return nil, err
	}
	if token == "" && (info.Private || (info.Gated != nil && info.Gated != false)) {
		return nil, fmt.Errorf("%w：%s 是受限（gated）或私有模型，需要设置 HF_TOKEN", ErrGated, name)
	}
	if !sha40.MatchString(info.SHA) {
		return nil, fmt.Errorf("HuggingFace 没有返回有效的提交 sha")
	}
	p := &Plan{Source: "HuggingFace（" + endpoint + "）", Commit: info.SHA}
	switch l := info.CardData.License.(type) {
	case string:
		p.Licenses = []string{l}
	case []any:
		for _, v := range l {
			if s, ok := v.(string); ok {
				p.Licenses = append(p.Licenses, s)
			}
		}
	}
	for _, s := range info.Siblings {
		if s.RFilename == ".gitattributes" {
			continue
		}
		if !names.SafeRelPath(s.RFilename) {
			return nil, fmt.Errorf("HuggingFace 返回了不安全的文件路径：%q", s.RFilename)
		}
		size, sha := s.Size, ""
		if s.LFS != nil {
			// size 与 lfs.size 可能缺失或不一致（镜像站尤其如此）：取较大者，避免把大模型算成几 MB
			if s.LFS.Size > size {
				size = s.LFS.Size
			}
			sha = validSHA(s.LFS.SHA256)
		}
		dl := endpoint + "/" + name + "/resolve/" + info.SHA + "/" + s.RFilename
		p.Files = append(p.Files, File{Path: s.RFilename, Size: size, SHA256: sha, Open: opener(dl, hdr)})
	}
	return p, nil
}

var shaRE = regexp.MustCompile(`^[a-f0-9]{64}$`)

func validSHA(s string) string {
	s = strings.ToLower(strings.TrimPrefix(s, "sha256:"))
	if shaRE.MatchString(s) {
		return s
	}
	return ""
}
