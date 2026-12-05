package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/sreyun/docker-registry-mirrors/internal/download"
	"github.com/sreyun/docker-registry-mirrors/internal/names"
	"github.com/sreyun/docker-registry-mirrors/internal/progress"
	"github.com/sreyun/docker-registry-mirrors/internal/registry"
)

// Ollama 以 Linux 服务运行时的模型目录
const ollamaServiceDir = "/usr/share/ollama/.ollama/models"

func runOllama(args []string) error {
	f := newFlags("ollama", "<模型[:标签]>", "下载 Ollama 模型到本机模型目录，之后直接 ollama run。\n默认先从镜像仓库下载（已同步时），没有时改从 Ollama 官方仓库下载")
	dir := f.String("dir", "", "Ollama 模型目录（默认 $OLLAMA_MODELS，Linux 服务为 "+ollamaServiceDir+"，否则 ~/.ollama/models）")
	conns := f.Int("c", 4, "单个大文件的并行连接数")
	source := f.String("source", "auto", "下载来源：auto、mirror、ollama")
	pos, err := f.parse(args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		f.Usage()
		return flag2help()
	}
	name, tag, err := names.Ollama(pos[0])
	if err != nil {
		return err
	}
	host, ns, err := f.mirrorTarget()
	if err != nil {
		return err
	}
	if *source != "auto" && *source != "mirror" && *source != "ollama" {
		return fmt.Errorf("--source 只能是 auto、mirror 或 ollama")
	}
	models, err := ollamaDir(*dir)
	if err != nil {
		return err
	}
	short := strings.TrimPrefix(name, "library/") + ":" + tag

	// 来源：镜像仓库里的同步副本，或 Ollama 官方仓库（同样是标准 Registry 接口，清单与 blob 完全一致）
	type src struct{ label, host, repo string }
	var srcs []src
	if *source != "ollama" {
		srcs = append(srcs, src{"镜像仓库 " + host, host, ns + "/" + names.OllamaHost + "/" + name})
	}
	if *source != "mirror" {
		srcs = append(srcs, src{"Ollama 官方仓库", names.OllamaHost, name})
	}
	var (
		client *registry.Client
		repo   string
		m      *registry.Manifest
		raw    []byte
		used   string
	)
	var reasons []string
	for _, s := range srcs {
		c := registry.New(s.host)
		mm, rr, err := c.GetManifest(s.repo, tag, registry.MediaDockerManifest, registry.MediaOCIManifest)
		if err == nil {
			client, repo, m, raw, used = c, s.repo, mm, rr, s.label
			break
		}
		msg := err.Error()
		if errors.Is(err, registry.ErrNotFound) {
			msg = "没有该模型"
		}
		reasons = append(reasons, s.label+"："+msg)
		if len(srcs) > 1 {
			fmt.Fprintf(os.Stderr, "%s，尝试下一个来源\n", reasons[len(reasons)-1])
		}
	}
	if m == nil {
		return fmt.Errorf("无法获取 Ollama 模型 %s：\n  %s\n  可以提交同步请求：swr-mirror request %s/%s:%s", short, strings.Join(reasons, "\n  "), names.OllamaHost, name, tag)
	}

	blobs := append([]registry.Descriptor{m.Config}, m.Layers...)
	var total int64
	for _, b := range blobs {
		if !registry.ValidDigest(b.Digest) {
			return fmt.Errorf("模型清单里有非法摘要：%q", b.Digest)
		}
		total += b.Size
	}
	fmt.Fprintf(os.Stderr, "来源：%s\n下载 %s（%s）→ %s\n", used, short, progress.Human(total), models)
	bar := progress.New(total)
	for _, b := range blobs {
		dst := filepath.Join(models, "blobs", "sha256-"+strings.TrimPrefix(b.Digest, "sha256:"))
		opt := download.Options{Conns: *conns, OnBytes: bar.Add, OnStatus: func(s string) { bar.Println("  %s", s) }}
		if _, err := client.Download(context.Background(), repo, b, dst, opt); err != nil {
			bar.Finish()
			return fmt.Errorf("%w（重新运行可续传）", err)
		}
	}
	bar.Finish()

	manifestPath := filepath.Join(models, "manifests", names.OllamaHost, filepath.FromSlash(name), tag)
	if err := os.MkdirAll(filepath.Dir(manifestPath), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(manifestPath, raw, 0o644); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "完成。运行：ollama run %s\n", short)
	if !strings.HasPrefix(used, "镜像仓库") {
		fmt.Fprintf(os.Stderr, "提示：同步到国内镜像仓库后下载更快更稳：swr-mirror request %s/%s:%s\n", names.OllamaHost, name, tag)
	}
	return nil
}

// ollamaDir 确定模型目录：参数 > OLLAMA_MODELS > Linux 服务目录（可写时）> ~/.ollama/models。
func ollamaDir(flagDir string) (string, error) {
	if flagDir != "" {
		return flagDir, nil
	}
	if d := os.Getenv("OLLAMA_MODELS"); d != "" {
		return d, nil
	}
	if runtime.GOOS == "linux" {
		if st, err := os.Stat(ollamaServiceDir); err == nil && st.IsDir() {
			if writable(ollamaServiceDir) {
				return ollamaServiceDir, nil
			}
			return "", fmt.Errorf("检测到 Ollama 以系统服务运行，模型目录 %s 归 ollama 用户所有。\n  请用：sudo -u ollama swr-mirror ollama ...，或用 --dir 指定目录", ollamaServiceDir)
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".ollama", "models"), nil
}

func writable(dir string) bool {
	f, err := os.CreateTemp(dir, ".swr-mirror-*")
	if err != nil {
		return false
	}
	name := f.Name()
	f.Close()
	os.Remove(name)
	return true
}
