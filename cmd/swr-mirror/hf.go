package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/sreyun/docker-registry-mirrors/internal/download"
	"github.com/sreyun/docker-registry-mirrors/internal/hfsource"
	"github.com/sreyun/docker-registry-mirrors/internal/names"
	"github.com/sreyun/docker-registry-mirrors/internal/progress"
	"github.com/sreyun/docker-registry-mirrors/internal/registry"
)

func runHF(args []string) error {
	f := newFlags("hf", "<组织/模型[@版本]>", "下载 HuggingFace 模型，还原成模型目录（可直接 vllm serve）。\n默认依次尝试：镜像仓库（已同步时最快、逐个校验 sha256）→ ModelScope → HuggingFace（hf-mirror.com）")
	dir := f.String("dir", "", "保存目录（默认 ./<模型名>）")
	jobs := f.Int("j", 3, "同时下载的文件数")
	conns := f.Int("c", 4, "单个大文件的并行连接数")
	source := f.String("source", "auto", "下载来源：auto、mirror、modelscope、hf")
	endpoint := f.String("hf-endpoint", envOr("HF_ENDPOINT", "https://hf-mirror.com"), "HuggingFace 地址（环境变量 HF_ENDPOINT）")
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

	ctx := context.Background()
	type attempt struct {
		key  string
		plan func() (*hfsource.Plan, error)
	}
	all := []attempt{
		{"mirror", func() (*hfsource.Plan, error) { return hfsource.FromSWR(registry.New(host), ns, name, rev) }},
		{"modelscope", func() (*hfsource.Plan, error) { return hfsource.FromModelScope(ctx, name, rev) }},
		{"hf", func() (*hfsource.Plan, error) {
			return hfsource.FromHF(ctx, *endpoint, os.Getenv("HF_TOKEN"), name, rev)
		}},
	}
	var order []attempt
	for _, a := range all {
		if *source == "auto" || *source == a.key {
			order = append(order, a)
		}
	}
	if len(order) == 0 {
		return fmt.Errorf("--source 只能是 auto、mirror、modelscope 或 hf")
	}

	var plan *hfsource.Plan
	var reasons []string
	for _, a := range order {
		p, err := a.plan()
		if err == nil {
			plan = p
			break
		}
		label := map[string]string{"mirror": "镜像仓库", "modelscope": "ModelScope", "hf": "HuggingFace"}[a.key]
		if errors.Is(err, download.ErrNotFound) {
			reasons = append(reasons, label+"：没有该模型")
		} else {
			reasons = append(reasons, label+"："+err.Error())
		}
		if len(order) > 1 {
			fmt.Fprintf(os.Stderr, "%s，尝试下一个来源\n", reasons[len(reasons)-1])
		}
	}
	if plan == nil {
		return fmt.Errorf("所有来源都无法获取 %s@%s：\n  %s\n  可以提交同步请求：swr-mirror request huggingface.co/%s", name, rev, strings.Join(reasons, "\n  "), name)
	}

	var total int64
	for _, fl := range plan.Files {
		total += fl.Size
	}
	commit := plan.Commit
	if len(commit) > 12 {
		commit = commit[:12]
	}
	fmt.Fprintf(os.Stderr, "来源：%s\n下载 %s@%s（版本 %s，%d 个文件，%s）→ %s\n", plan.Source, name, rev, commit, len(plan.Files), progress.Human(total), out)
	if err := downloadFiles(ctx, plan.Files, out, *jobs, *conns, total); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "完成。vLLM 运行：vllm serve %s --served-model-name %s\n", out, name)
	if !strings.HasPrefix(plan.Source, "镜像仓库") {
		fmt.Fprintf(os.Stderr, "提示：同步到国内镜像仓库后下载更快更稳：swr-mirror request huggingface.co/%s\n", name)
	}
	return nil
}

// downloadFiles 并发下载多个文件到 out 目录，显示合计进度。
func downloadFiles(ctx context.Context, files []hfsource.File, out string, jobs, conns int, total int64) error {
	if jobs < 1 {
		jobs = 1
	}
	bar := progress.New(total)
	work := make(chan hfsource.File)
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		errs []error
	)
	for i := 0; i < jobs; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for fl := range work {
				opt := download.Options{Conns: conns, OnBytes: bar.Add, OnStatus: func(s string) { bar.Println("  %s", s) }}
				skipped, err := download.File(ctx, filepath.Join(out, filepath.FromSlash(fl.Path)), fl.Size, fl.SHA256, fl.Open, opt)
				switch {
				case err != nil:
					mu.Lock()
					errs = append(errs, fmt.Errorf("%s：%w", fl.Path, err))
					mu.Unlock()
				case skipped:
					bar.Println("  已存在 %s", fl.Path)
				default:
					bar.Println("  完成 %s（%s）", fl.Path, progress.Human(fl.Size))
				}
			}
		}()
	}
	for _, fl := range files {
		work <- fl
	}
	close(work)
	wg.Wait()
	bar.Finish()
	if len(errs) > 0 {
		return fmt.Errorf("%d 个文件下载失败（重新运行可续传）：%w", len(errs), errors.Join(errs...))
	}
	return nil
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
