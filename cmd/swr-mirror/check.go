package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/sreyun/docker-registry-mirrors/internal/names"
	"github.com/sreyun/docker-registry-mirrors/internal/upstream"
)

// checkResult 是 check --json 的输出格式（同步工作流据此生成回复）。
type checkResult struct {
	Input       string   `json:"input"`
	Kind        string   `json:"kind"` // image / file / hf
	Name        string   `json:"name"` // 规范化后的名称（同步时使用）
	OK          bool     `json:"ok"`
	Unknown     bool     `json:"unknown"`
	Reason      string   `json:"reason,omitempty"`
	Suggestions []string `json:"suggestions,omitempty"`
}

func runCheck(args []string) error {
	f := newFlags("check", "<名称或地址>...", "检查镜像 / Ollama 模型 / HuggingFace 模型 / GitHub Release 文件在上游是否存在，写错时给出纠正建议")
	asJSON := f.Bool("json", false, "每项输出一行 JSON（供脚本使用）")
	asTSV := f.Bool("tsv", false, "每项输出一行：状态（ok / unknown / missing）、名称、原因、建议（以 | 分隔），以制表符分隔（供 shell 脚本使用）")
	// 私有化同步服务可把 HuggingFace 指向镜像站（与同步使用同一地址）
	if v := os.Getenv("HF_ENDPOINT_SYNC"); v != "" {
		upstream.HFEndpoint = strings.TrimSuffix(v, "/")
	}
	pos, err := f.parse(args)
	if err != nil {
		return err
	}
	if len(pos) == 0 {
		f.Usage()
		return flag2help()
	}
	bad := 0
	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	for _, in := range pos {
		r := checkOne(in)
		if !r.OK && !r.Unknown {
			bad++
		}
		if *asJSON {
			_ = enc.Encode(r)
			continue
		}
		if *asTSV {
			status := "missing"
			switch {
			case r.OK:
				status = "ok"
			case r.Unknown:
				status = "unknown"
			}
			name := r.Name
			if name == "" {
				name = r.Input
			}
			fmt.Printf("%s\t%s\t%s\t%s\n", status, tsvField(name), tsvField(r.Reason), tsvField(strings.Join(r.Suggestions, "|")))
			continue
		}
		printCheck(r)
	}
	if bad > 0 && !*asJSON && !*asTSV {
		return fmt.Errorf("%d 项在上游不存在", bad)
	}
	return nil
}

// checkOne 规范化输入并检查上游；名称不合法时 Reason 说明原因。
func checkOne(in string) checkResult {
	r := checkResult{Input: in}
	tmpl, name, err := classify(in)
	r.Kind = map[string]string{"sync-image.yml": "image", "sync-file.yml": "file", "sync-model.yml": "hf"}[tmpl]
	if err != nil {
		r.Reason = err.Error()
		// 「组织/模型」形式且带大写字母，多半是漏写了 huggingface.co/ 的 HuggingFace 模型
		if r.Kind == "image" {
			if n, rev, herr := names.HF(in); herr == nil {
				hf := "huggingface.co/" + n
				if rev != "main" {
					hf += "@" + rev
				}
				r.Reason += "；如果是 HuggingFace 模型，请写成 " + hf
				r.Suggestions = []string{hf}
			}
		}
		return r
	}
	r.Name = name
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var res upstream.Result
	switch r.Kind {
	case "image":
		res = upstream.CheckImage(ctx, name)
	case "file":
		res = upstream.CheckFile(ctx, name)
	case "hf":
		n, rev, _ := names.HF(name)
		res = upstream.CheckHF(ctx, n, rev)
	}
	r.OK, r.Unknown, r.Reason, r.Suggestions = res.OK, res.Unknown, res.Reason, res.Suggestions
	return r
}

func printCheck(r checkResult) {
	switch {
	case r.OK:
		fmt.Printf("✓ %s：上游存在\n", r.Name)
	case r.Unknown:
		fmt.Printf("? %s：%s\n", r.Name, r.Reason)
	default:
		label := r.Name
		if label == "" {
			label = r.Input
		}
		fmt.Printf("✗ %s：%s\n", label, r.Reason)
		if len(r.Suggestions) > 0 {
			fmt.Println("  你要的是不是：")
			for _, s := range r.Suggestions {
				fmt.Println("    " + s)
			}
		}
	}
}

// runNormalize 是给同步工作流用的内部命令：输出规范化结果，保证脚本与命令行工具使用同一套规则。
//
//	swr-mirror normalize image <输入>   → docker.io/library/nginx:latest
//	swr-mirror normalize file  <输入>   → <url>\t<仓库>\t<标签>\t<文件名>
//	swr-mirror normalize hf    <输入>   → <组织/模型>\t<版本>
func runNormalize(args []string) error {
	if len(args) != 2 {
		return errors.New("用法：swr-mirror normalize image|file|hf <输入>")
	}
	switch args[0] {
	case "image":
		ref, err := names.Image(args[1])
		if err != nil {
			return err
		}
		fmt.Println(ref)
	case "file":
		u, repo, tag, file, err := names.File(args[1])
		if err != nil {
			return err
		}
		fmt.Printf("%s\t%s\t%s\t%s\n", u, repo, tag, file)
	case "hf":
		n, rev, err := names.HF(args[1])
		if err != nil {
			return err
		}
		fmt.Printf("%s\t%s\n", n, rev)
	default:
		return fmt.Errorf("未知类型：%s", args[0])
	}
	return nil
}

// tsvField 去掉会破坏一行一项格式的字符（制表符、换行、反引号）。
func tsvField(s string) string {
	return strings.NewReplacer("\t", " ", "\r", " ", "\n", " ", "`", "").Replace(s)
}

// suggestText 生成"你要的是不是"提示，供 request 使用。
func suggestText(r checkResult) string {
	if len(r.Suggestions) == 0 {
		return ""
	}
	return "\n  你要的是不是：\n    " + strings.Join(r.Suggestions, "\n    ")
}
