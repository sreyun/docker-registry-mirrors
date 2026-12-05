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
	noCheck := f.Bool("no-check", false, "不检查上游是否存在")
	pos, err := f.parse(args)
	if err != nil {
		return err
	}
	if len(pos) == 0 {
		f.Usage()
		return flag2help()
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
