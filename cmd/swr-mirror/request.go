package main

import (
	"flag"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"

	"github.com/sreyun/docker-registry-mirrors/internal/names"
)

func runRequest(args []string) error {
	f := newFlags("request", "<名称或地址>...", "在浏览器中打开已填好标题的同步请求（GitHub Issue），按内容自动选择模板")
	printOnly := f.Bool("print", false, "只打印链接，不打开浏览器")
	pos, err := f.parse(args)
	if err != nil {
		return err
	}
	if len(pos) == 0 {
		f.Usage()
		return flag2help()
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

func classify(in string) (template, title string, err error) {
	s := strings.TrimSpace(in)
	low := strings.ToLower(s)
	switch {
	case strings.Contains(low, "github.com/") && strings.Contains(low, "/releases/download/"):
		u, _, _, _, err := names.File(s)
		return "sync-file.yml", u, err
	case strings.Contains(low, "huggingface.co/") || strings.HasPrefix(low, "hf.co/"):
		name, rev, err := names.HF(s)
		if rev != "main" {
			name += "@" + rev
		}
		return "sync-model.yml", "huggingface.co/" + name, err
	default:
		ref, err := names.Image(s)
		return "sync-image.yml", ref, err
	}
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
