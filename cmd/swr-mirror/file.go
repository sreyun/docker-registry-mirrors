package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"

	"github.com/sreyun/docker-registry-mirrors/internal/download"
	"github.com/sreyun/docker-registry-mirrors/internal/names"
	"github.com/sreyun/docker-registry-mirrors/internal/progress"
	"github.com/sreyun/docker-registry-mirrors/internal/registry"
)

func runFile(args []string) error {
	f := newFlags("file", "<GitHub Release 下载地址>", "下载 GitHub Release 文件（用法与直接下载 GitHub 地址一样）。\n默认先从镜像仓库下载（已同步时，校验 sha256），没有时直接从 GitHub 下载")
	output := f.String("o", "", "保存路径（默认原文件名）")
	conns := f.Int("c", 4, "大文件的并行连接数")
	source := f.String("source", "auto", "下载来源：auto、mirror、github")
	pos, err := f.parse(args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		f.Usage()
		return flag2help()
	}
	url, repo, tag, filename, err := names.File(pos[0])
	if err != nil {
		return err
	}
	host, ns, err := f.mirrorTarget()
	if err != nil {
		return err
	}
	if *source != "auto" && *source != "mirror" && *source != "github" {
		return fmt.Errorf("--source 只能是 auto、mirror 或 github")
	}
	dst := *output
	if dst == "" {
		dst = filename
	}
	ctx := context.Background()

	var (
		size    int64
		sha     string
		open    download.OpenFunc
		srcName string
	)
	if *source != "github" {
		client := registry.New(host)
		full := ns + "/" + repo
		m, _, err := client.GetManifest(full, tag, registry.MediaOCIManifest)
		switch {
		case err == nil:
			for _, l := range m.Layers {
				if l.MediaType == "application/octet-stream" && registry.ValidDigest(l.Digest) {
					size, sha, open, srcName = l.Size, l.Digest, client.BlobOpener(full, l.Digest), "镜像仓库 "+host
					break
				}
			}
			if open == nil {
				return errors.New("无法解析文件清单")
			}
		case errors.Is(err, registry.ErrNotFound) && *source == "auto":
			fmt.Fprintln(os.Stderr, "镜像仓库里还没有这个文件，直接从 GitHub 下载")
		case errors.Is(err, registry.ErrNotFound):
			return notSynced(filename, url)
		default:
			if *source == "mirror" {
				return err
			}
			fmt.Fprintf(os.Stderr, "镜像仓库暂时无法访问（%v），直接从 GitHub 下载\n", err)
		}
	}
	if open == nil {
		open, srcName = githubOpener(url), "GitHub"
		size = contentLength(ctx, url) // GitHub 不提供 sha256，只能校验大小
	}

	fmt.Fprintf(os.Stderr, "来源：%s\n下载 %s（%s）→ %s\n", srcName, filename, sizeText(size), dst)
	bar := progress.New(size)
	skipped, err := download.File(ctx, dst, size, sha, open, download.Options{Conns: *conns, OnBytes: bar.Add, OnStatus: func(s string) { bar.Println("  %s", s) }})
	bar.Finish()
	if err != nil {
		return fmt.Errorf("%w（重新运行可续传）", err)
	}
	switch {
	case skipped:
		fmt.Fprintf(os.Stderr, "已存在且校验通过：%s\n", dst)
	case sha != "":
		fmt.Fprintf(os.Stderr, "完成：%s（sha256 %s）\n", dst, sha[7:])
	default:
		fmt.Fprintf(os.Stderr, "完成：%s\n提示：同步到国内镜像仓库后下载更快，且会校验 sha256：swr-mirror request %s\n", dst, url)
	}
	return nil
}

func githubOpener(url string) download.OpenFunc {
	client := &http.Client{Transport: registry.Transport()}
	return func(ctx context.Context, start, end int64) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "swr-mirror/"+version)
		if r := registry.RangeHeader(start, end); r != "" {
			req.Header.Set("Range", r)
		}
		resp, err := client.Do(req)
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

// contentLength 用 HEAD 请求获取文件大小（跟随跳转），失败时返回 0（未知）。
func contentLength(ctx context.Context, url string) int64 {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, url, nil)
	if err != nil {
		return 0
	}
	req.Header.Set("User-Agent", "swr-mirror/"+version)
	resp, err := (&http.Client{Transport: registry.Transport()}).Do(req)
	if err != nil {
		return 0
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.ContentLength < 0 {
		return 0
	}
	return resp.ContentLength
}

func sizeText(n int64) string {
	if n <= 0 {
		return "大小未知"
	}
	return progress.Human(n)
}
