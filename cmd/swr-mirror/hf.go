package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/sreyun/docker-registry-mirrors/internal/names"
	"github.com/sreyun/docker-registry-mirrors/internal/progress"
	"github.com/sreyun/docker-registry-mirrors/internal/registry"
)

const titleAnnotation = "org.opencontainers.image.title"

func runHF(args []string) error {
	f := newFlags("hf", "<组织/模型[@版本]>", "下载已同步的 HuggingFace 模型，还原成模型目录（可直接 vllm serve）")
	dir := f.String("dir", "", "保存目录（默认 ./<模型名>）")
	jobs := f.Int("j", 4, "同时下载的文件数")
	pos, err := f.parse(args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		f.Usage()
		return flag2help()
	}
	name, rev, err := names.HF(pos[0])
	if err != nil {
		return err
	}
	host, ns, err := f.mirrorTarget()
	if err != nil {
		return err
	}
	out := *dir
	if out == "" {
		out = "." + string(filepath.Separator) + name[strings.Index(name, "/")+1:]
	}
	if *jobs < 1 {
		*jobs = 1
	}

	client := registry.New(host)
	repo := ns + "/" + names.HFRepo(name)
	m, _, err := client.GetManifest(repo, rev, registry.MediaOCIManifest)
	if errors.Is(err, registry.ErrNotFound) {
		return notSynced(name+"@"+rev, "huggingface.co/"+name)
	}
	if err != nil {
		return err
	}

	// 先整体校验路径，任何一个不安全就拒绝，防止写到目录外
	var total int64
	for _, l := range m.Layers {
		p := l.Annotations[titleAnnotation]
		if !names.SafeRelPath(p) || !registry.ValidDigest(l.Digest) {
			return fmt.Errorf("清单里有不安全的文件路径或摘要：%q", p)
		}
		total += l.Size
	}
	commit := m.Annotations["org.opencontainers.image.revision"]
	if len(commit) > 12 {
		commit = commit[:12]
	}
	fmt.Fprintf(os.Stderr, "下载 %s@%s（提交 %s，%d 个文件，%s）→ %s\n", name, rev, commit, len(m.Layers), progress.Human(total), out)

	bar := progress.New(total)
	work := make(chan registry.Descriptor)
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		errs []error
	)
	for i := 0; i < *jobs; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for l := range work {
				p := l.Annotations[titleAnnotation]
				skipped, err := client.Download(repo, l, filepath.Join(out, filepath.FromSlash(p)), bar.Add)
				switch {
				case err != nil:
					mu.Lock()
					errs = append(errs, fmt.Errorf("%s：%w", p, err))
					mu.Unlock()
				case skipped:
					bar.Println("  已存在 %s", p)
				default:
					bar.Println("  完成 %s（%s）", p, progress.Human(l.Size))
				}
			}
		}()
	}
	for _, l := range m.Layers {
		work <- l
	}
	close(work)
	wg.Wait()
	bar.Finish()
	if len(errs) > 0 {
		return fmt.Errorf("%d 个文件下载失败（重新运行可续传）：%w", len(errs), errors.Join(errs...))
	}
	fmt.Fprintf(os.Stderr, "完成。vLLM 运行：vllm serve %s --served-model-name %s\n", out, name)
	return nil
}
