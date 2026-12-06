package main

import (
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/sreyun/docker-registry-mirrors/internal/extract"
	"github.com/sreyun/docker-registry-mirrors/internal/names"
)

func runRequest(args []string) error {
	f := newFlags("request", "<名称或地址>...", "提交同步请求：默认在浏览器中打开已填好标题的 GitHub Issue；设置了 SWR_MIRROR_SERVER 时直接提交到私有化同步服务")
	printOnly := f.Bool("print", false, "只打印链接，不打开浏览器")
	noCheck := f.Bool("no-check", false, "不检查上游是否存在")
	wait := f.Bool("wait", false, "私有化同步服务：等待同步完成并显示结果")
	amd64 := f.Bool("amd64-only", false, "私有化同步服务：镜像只同步 linux/amd64（适合超大镜像）")
	var files multiFlag
	f.Var(&files, "f", "从文件提取镜像：Kubernetes 清单、Helm Chart（.tgz / values.yaml / helm template 输出）、docker-compose、Dockerfile；- 表示标准输入，可重复")
	pos, err := f.parse(args)
	if err != nil {
		return err
	}
	for _, path := range files {
		imgs, err := imagesFromFile(path)
		if err != nil {
			return err
		}
		pos = append(pos, imgs...)
	}
	if len(pos) == 0 {
		f.Usage()
		return flag2help()
	}
	// 私有化部署：上游检查由同步服务完成（服务端可以走代理，客户端所在内网可能访问不了上游）
	if serverURL() != "" {
		return requestViaServer(pos, *wait, !*amd64)
	}

	// 先检查上游：名字写错是同步失败最常见的原因，在提交前拦下来并给出建议
	if !*noCheck {
		var problems []string
		for _, in := range pos {
			r := checkOne(in)
			switch {
			case r.OK:
			case r.Unknown:
				fmt.Fprintf(os.Stderr, "提示：无法确认 %s 是否存在（%s），仍然提交\n", r.Name, r.Reason)
			default:
				label := r.Name
				if label == "" {
					label = r.Input
				}
				problems = append(problems, fmt.Sprintf("%s：%s%s", label, r.Reason, suggestText(r)))
			}
		}
		if len(problems) > 0 {
			return fmt.Errorf("以下内容在上游不存在，没有打开同步请求：\n%s\n确认无误时可加 --no-check 跳过检查", strings.Join(problems, "\n"))
		}
	}

	// 按模板分组：镜像与 Ollama 模型 → sync-image，HuggingFace → sync-model，GitHub Release → sync-file
	groups := map[string][]string{}
	order := []string{}
	for _, in := range pos {
		tmpl, title, err := classify(in)
		if err != nil {
			return err
		}
		if _, ok := groups[tmpl]; !ok {
			order = append(order, tmpl)
		}
		groups[tmpl] = append(groups[tmpl], title)
	}
	for _, tmpl := range order {
		q := url.Values{"template": {tmpl}, "title": {strings.Join(groups[tmpl], ", ")}}
		link := fmt.Sprintf(issueBaseURL, repoName()) + "?" + q.Encode()
		if *printOnly || openBrowser(link) != nil {
			fmt.Println(link)
			continue
		}
		fmt.Fprintf(os.Stderr, "已在浏览器中打开同步请求：%s\n", strings.Join(groups[tmpl], ", "))
	}
	fmt.Fprintln(os.Stderr, "提交 Issue 后会自动同步，完成时机器人会在 Issue 里回复。")
	return nil
}

// imagesFromFile 从清单文件中提取镜像（internal/extract），并把无法确定的引用提示出来。
func imagesFromFile(path string) ([]string, error) {
	var data []byte
	var err error
	if path == "-" {
		data, err = io.ReadAll(io.LimitReader(os.Stdin, 64<<20))
	} else {
		data, err = os.ReadFile(path)
	}
	if err != nil {
		return nil, err
	}
	res, err := extract.Extract(filepath.Base(path), data)
	if err != nil {
		return nil, fmt.Errorf("%s：%w", path, err)
	}
	for _, w := range res.Warnings {
		fmt.Fprintln(os.Stderr, "提示：", w)
	}
	if len(res.Images) == 0 {
		return nil, fmt.Errorf("%s 中没有找到镜像", path)
	}
	fmt.Fprintf(os.Stderr, "从 %s 找到 %d 个镜像：\n  %s\n", path, len(res.Images), strings.Join(res.Images, "\n  "))
	return res.Images, nil
}

// classify 返回输入对应的 Issue 模板与标题。
func classify(in string) (template, title string, err error) {
	kind, title, err := names.Classify(in)
	tmpl := map[string]string{names.KindImage: "sync-image.yml", names.KindHF: "sync-model.yml", names.KindFile: "sync-file.yml"}[kind]
	return tmpl, title, err
}

func openBrowser(link string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", link)
	case "darwin":
		cmd = exec.Command("open", link)
	default:
		cmd = exec.Command("xdg-open", link)
	}
	return cmd.Start()
}

// flag2help 让"缺少参数"与 -h 一样只显示用法，不再额外打印错误。
func flag2help() error { return flag.ErrHelp }
