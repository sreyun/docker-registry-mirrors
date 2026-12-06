// swr-mirror：从华为云 SWR 等国内镜像仓库获取已同步的容器镜像、Ollama / HuggingFace 模型与 GitHub Release 文件。
//
// 同步请求通过 GitHub Issue 提交（swr-mirror request），本工具负责在国内下载。
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"runtime"
	"strings"

	"github.com/sreyun/docker-registry-mirrors/internal/registry"
	"github.com/sreyun/docker-registry-mirrors/internal/targets"
)

// 由 GoReleaser 通过 -ldflags 注入
var (
	version = "dev"
	commit  = "none"
)

const (
	defaultRepo  = "sreyun/docker-registry-mirrors"
	envMirror    = "SWR_MIRROR"
	envRepo      = "SWR_MIRROR_REPO"
	envIndexURL  = "SWR_MIRROR_INDEX"
	envServer    = "SWR_MIRROR_SERVER" // 私有化部署的同步服务地址，如 http://192.168.1.10:8080
	envToken     = "SWR_MIRROR_TOKEN"  // 向私有化服务提交同步请求用的令牌
	envLayout    = "SWR_MIRROR_LAYOUT" // flat：仓库名压平成一级（阿里云 / 腾讯云个人版）
	envUser      = "SWR_MIRROR_USERNAME"
	envPassword  = "SWR_MIRROR_PASSWORD"
	issueBaseURL = "https://github.com/%s/issues/new"
)

// 预置的镜像仓库：<域名>/<命名空间>
var mirrorPresets = map[string]string{
	"huawei": "swr.cn-east-3.myhuaweicloud.com/sreyun",
}

type command struct {
	name    string
	args    string
	summary string
	run     func(args []string) error
}

var commands []command

func init() {
	commands = []command{
		{"image", "<镜像>...", "拉取已同步的容器镜像并改回原名（docker / podman / nerdctl）", runImage},
		{"ollama", "<模型[:标签]>", "下载 Ollama 模型到本机模型目录，之后直接 ollama run", runOllama},
		{"hf", "<组织/模型[@版本]>", "下载 HuggingFace 模型目录，之后可直接 vllm serve", runHF},
		{"file", "<GitHub Release 下载地址>", "下载已同步的 GitHub Release 文件", runFile},
		{"search", "[关键字]", "搜索已同步的镜像、模型与文件", runSearch},
		{"check", "<名称或地址>...", "检查上游是否存在，写错时给出纠正建议", runCheck},
		{"request", "<名称或地址>...", "提交同步请求（GitHub Issue，或私有化部署的同步服务）", runRequest},
		{"serve", "", "运行私有化同步服务（Web 页面 + API，通常用 docker compose 部署）", runServe},
		{"version", "", "显示版本", func([]string) error {
			fmt.Printf("swr-mirror %s (%s) %s/%s\n", version, commit, runtime.GOOS, runtime.GOARCH)
			return nil
		}},
	}
}

func usage() {
	fmt.Fprintf(os.Stderr, `swr-mirror %s：国内快速获取海外容器镜像、模型与文件

用法：swr-mirror <命令> [参数] [选项]

命令：
`, version)
	for _, c := range commands {
		fmt.Fprintf(os.Stderr, "  %-8s %-26s %s\n", c.name, c.args, c.summary)
	}
	fmt.Fprintf(os.Stderr, `
通用选项：
  --mirror <名称或地址>  镜像仓库，预置 huawei，或写成 [http://]<域名>/<命名空间>（环境变量 %s）

私有化部署：设置 %s=http://<主机>:8080 后，镜像仓库地址从同步服务自动获取，
request 直接提交到同步服务（令牌放在 %s）；需要登录的仓库用 %s / %s。

示例：
  swr-mirror image nginx:1.27
  swr-mirror ollama qwen3:0.6b
  swr-mirror hf Qwen/Qwen3-0.6B
  swr-mirror file https://github.com/jqlang/jq/releases/download/jq-1.8.2/jq-linux-amd64
  swr-mirror search vllm
  swr-mirror request vllm/vllm-openai:latest

还没同步的内容，用 swr-mirror request 提交同步请求。项目主页：https://github.com/%s
`, envMirror, envServer, envToken, envUser, envPassword, repoName())
}

func main() {
	// 允许把 --mirror 写在命令前：swr-mirror --mirror huawei image nginx
	for len(os.Args) >= 2 && strings.HasPrefix(os.Args[1], "--mirror") {
		if v, ok := strings.CutPrefix(os.Args[1], "--mirror="); ok {
			os.Setenv(envMirror, v)
			os.Args = append(os.Args[:1], os.Args[2:]...)
		} else if os.Args[1] == "--mirror" && len(os.Args) >= 3 {
			os.Setenv(envMirror, os.Args[2])
			os.Args = append(os.Args[:1], os.Args[3:]...)
		} else {
			break
		}
	}
	if len(os.Args) < 2 || os.Args[1] == "-h" || os.Args[1] == "--help" || os.Args[1] == "help" {
		usage()
		if len(os.Args) < 2 {
			os.Exit(2)
		}
		return
	}
	if os.Args[1] == "--version" || os.Args[1] == "-v" {
		os.Args[1] = "version"
	}
	// 内部命令：供同步工作流使用，不在帮助中列出
	if internal, ok := map[string]func([]string) error{"normalize": runNormalize, "swr": runSWR, "modelpack": runModelpack, "manifest-info": runManifestInfo, "targets": runTargets}[os.Args[1]]; ok {
		if err := internal(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, "错误："+err.Error())
			os.Exit(1)
		}
		return
	}
	for _, c := range commands {
		if c.name == os.Args[1] {
			if err := c.run(os.Args[2:]); err != nil {
				if !errors.Is(err, flag.ErrHelp) {
					fmt.Fprintln(os.Stderr, "错误："+err.Error())
				}
				os.Exit(1)
			}
			return
		}
	}
	fmt.Fprintf(os.Stderr, "未知命令：%s\n\n", os.Args[1])
	usage()
	os.Exit(2)
}

// flags 是各子命令共用的选项集合。
type flags struct {
	*flag.FlagSet
	mirror string
	layout string // 路径布局：nested（默认）或 flat
	plain  bool   // 镜像仓库走 HTTP（--mirror http://…）
	host   string // mirrorTarget 解析出的镜像仓库域名
}

func newFlags(name, args, summary string) *flags {
	f := &flags{FlagSet: flag.NewFlagSet(name, flag.ContinueOnError)}
	f.StringVar(&f.mirror, "mirror", os.Getenv(envMirror), "镜像仓库：预置 huawei，或 <域名>/<命名空间>")
	f.StringVar(&f.layout, "layout", os.Getenv(envLayout), "镜像仓库的路径布局：nested（默认）或 flat（阿里云 / 腾讯云个人版，仓库名压平成一级）")
	f.Usage = func() {
		fmt.Fprintf(os.Stderr, "%s\n\n用法：swr-mirror %s %s [选项]\n\n选项：\n", summary, name, args)
		f.PrintDefaults()
	}
	return f
}

// parse 允许选项与位置参数交错出现（标准库 flag 遇到第一个位置参数就停止解析）。
func (f *flags) parse(args []string) ([]string, error) {
	var pos []string
	for {
		if err := f.Parse(args); err != nil {
			return nil, err
		}
		args = f.Args()
		if len(args) == 0 {
			return pos, nil
		}
		if args[0] == "--" {
			return append(pos, args[1:]...), nil
		}
		pos = append(pos, args[0])
		args = args[1:]
	}
}

// mirrorTarget 解析 --mirror，返回仓库域名与命名空间。
// 未指定 --mirror 但设置了 SWR_MIRROR_SERVER 时，从私有化同步服务获取镜像仓库地址。
func (f *flags) mirrorTarget() (host, namespace string, err error) {
	m := strings.TrimSpace(f.mirror)
	if m == "" && serverURL() != "" {
		cfg, err := fetchServerConfig()
		if err != nil {
			return "", "", fmt.Errorf("无法从同步服务（%s）获取镜像仓库地址：%w", serverURL(), err)
		}
		m = cfg.Mirror
		if f.layout == "" {
			f.layout = cfg.Layout
		}
	}
	if f.layout != "" && f.layout != targets.LayoutNested && f.layout != targets.LayoutFlat {
		return "", "", fmt.Errorf("--layout 只能是 nested 或 flat")
	}
	if m == "" {
		m = "huawei"
	}
	if p, ok := mirrorPresets[strings.ToLower(m)]; ok {
		m = p
	}
	if strings.HasPrefix(strings.ToLower(m), "http://") {
		f.plain = true
	}
	m = strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(m, "https://"), "http://"), "/")
	host, namespace, ok := strings.Cut(m, "/")
	if !ok || host == "" || namespace == "" {
		return "", "", fmt.Errorf("--mirror 格式应为 [http://]<域名>/<命名空间> 或预置名称（%s）", presetNames())
	}
	f.host = host
	return host, namespace, nil
}

// repo 返回逻辑路径（如 docker.io/library/nginx）在镜像仓库中的完整仓库名：<命名空间>/<路径>，flat 布局时压平。
func (f *flags) repo(ns, path string) string {
	if f.layout == targets.LayoutFlat {
		return ns + "/" + targets.Flat(path)
	}
	return ns + "/" + path
}

// client 返回访问 host 的客户端：镜像仓库本身按 --mirror 的协议与 SWR_MIRROR_USERNAME / PASSWORD 访问，
// 其他来源（Ollama 官方仓库等）匿名走 HTTPS。
func (f *flags) client(host string) *registry.Client {
	c := registry.New(host)
	c.UserAgent = "swr-mirror/" + version
	if host == f.host {
		if f.plain {
			c.Scheme = "http"
		}
		c.Username, c.Password = os.Getenv(envUser), os.Getenv(envPassword)
	}
	return c
}

func presetNames() string {
	var n []string
	for k := range mirrorPresets {
		n = append(n, k)
	}
	return strings.Join(n, "、")
}

func repoName() string {
	if r := os.Getenv(envRepo); r != "" {
		return r
	}
	return defaultRepo
}

// notSynced 生成"尚未同步"的提示。
func notSynced(what, requestArg string) error {
	if serverURL() != "" {
		return fmt.Errorf("镜像仓库里还没有 %s。\n  提交同步请求：swr-mirror request --wait %s\n  同步完成后重新运行本命令即可", what, requestArg)
	}
	return fmt.Errorf("镜像仓库里还没有 %s。\n  提交同步请求：swr-mirror request %s\n  同步完成后重新运行本命令即可", what, requestArg)
}
