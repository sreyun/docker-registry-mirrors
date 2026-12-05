package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/sreyun/docker-registry-mirrors/internal/names"
	"github.com/sreyun/docker-registry-mirrors/internal/progress"
	"github.com/sreyun/docker-registry-mirrors/internal/registry"
)

// Ollama 以 Linux 服务运行时的模型目录
const ollamaServiceDir = "/usr/share/ollama/.ollama/models"

func runOllama(args []string) error {
	f := newFlags("ollama", "<模型[:标签]>", "下载已同步的 Ollama 模型到本机模型目录，之后直接 ollama run")
	dir := f.String("dir", "", "Ollama 模型目录（默认 $OLLAMA_MODELS，Linux 服务为 "+ollamaServiceDir+"，否则 ~/.ollama/models）")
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
	models, err := ollamaDir(*dir)
	if err != nil {
		return err
	}

	client := registry.New(host)
	repo := ns + "/" + names.OllamaHost + "/" + name
	m, raw, err := client.GetManifest(repo, tag, registry.MediaDockerManifest, registry.MediaOCIManifest)
	short := strings.TrimPrefix(name, "library/") + ":" + tag
	if errors.Is(err, registry.ErrNotFound) {
		return notSynced("Ollama 模型 "+short, names.OllamaHost+"/"+name+":"+tag)
	}
	if err != nil {
		return err
	}

	blobs := append([]registry.Descriptor{m.Config}, m.Layers...)
	var total int64
	for _, b := range blobs {
		total += b.Size
	}
	fmt.Fprintf(os.Stderr, "下载 %s（%s）→ %s\n", short, progress.Human(total), models)
	bar := progress.New(total)
	for _, b := range blobs {
		if !registry.ValidDigest(b.Digest) {
			bar.Finish()
			return fmt.Errorf("模型清单里有非法摘要：%q", b.Digest)
		}
		dst := filepath.Join(models, "blobs", "sha256-"+strings.TrimPrefix(b.Digest, "sha256:"))
		if _, err := client.Download(repo, b, dst, bar.Add); err != nil {
			bar.Finish()
			return err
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
