// Package server 是私有化部署的同步服务（swr-mirror serve）：
// 用 Web 页面 / HTTP API 代替 GitHub Issue 与 Actions，任务排队后调用与 GitHub 工作流相同的同步脚本
// （.github/scripts/sync-*.sh），同步到自己的镜像仓库（自带的 registry:2、Harbor、华为云 SWR、阿里云 ACR 等）。
package server

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Config 来自环境变量（docker-compose 的 .env）。
type Config struct {
	Listen       string // 监听地址，默认 :8080
	DataDir      string // 任务记录、日志、临时文件
	ScriptsDir   string // 同步脚本目录（镜像内为 /opt/swr-mirror/scripts）
	ToolsDir     string // 客户端脚本（hf-pull.sh 等），在 /tools/ 下提供
	DownloadsDir string // 各平台 swr-mirror 命令行工具，在 /dl/ 下提供
	AdminToken   string // 提交、重试、取消任务需要的令牌
	ReadAuth     bool   // true 时查看任务与清单也需要令牌

	Registry       string // 推送目标，如 registry:5000、harbor.example.com、swr.cn-east-3.myhuaweicloud.com
	Namespace      string // 目标命名空间 / 项目
	Username       string // 目标仓库登录凭据（华为云 SWR 可改用 HW_AK / HW_SK）
	Password       string
	PlainHTTP      bool   // 目标仓库走 HTTP（自带的 registry:2）
	Insecure       bool   // 目标仓库使用自签名证书
	PublicRegistry string // 客户端拉取用的地址；为空时按访问地址推算（见 publicRegistry）
	PublicPlain    bool   // 客户端是否走 HTTP：PUBLIC_REGISTRY 写了 https:// / http:// 时以它为准，否则与 PlainHTTP 相同
	PublicURL      string // 本服务对外地址；为空时按请求的 Host 推算
	PublicPort     string // 推算客户端地址时使用的端口（compose 的 REGISTRY_PORT）

	Workers    int
	JobTimeout time.Duration
	KeepJobs   int
	Version    string
}

var (
	hostRE = regexp.MustCompile(`^[A-Za-z0-9.-]+(:[0-9]{1,5})?$`)
	nsRE   = regexp.MustCompile(`^[a-z0-9]+([._/-][a-z0-9]+)*$`)
)

// LoadConfig 读取并校验配置。
func LoadConfig(version string) (*Config, error) {
	c := &Config{
		Listen:         env("LISTEN", ":8080"),
		DataDir:        env("DATA_DIR", "/data"),
		ScriptsDir:     env("SCRIPTS_DIR", "/opt/swr-mirror/scripts"),
		ToolsDir:       env("TOOLS_DIR", "/opt/swr-mirror/tools"),
		DownloadsDir:   env("DOWNLOADS_DIR", "/opt/swr-mirror/dl"),
		AdminToken:     os.Getenv("ADMIN_TOKEN"),
		ReadAuth:       os.Getenv("READ_AUTH") == "true",
		Registry:       strings.TrimSuffix(trimScheme(os.Getenv("REGISTRY")), "/"),
		Namespace:      env("NAMESPACE", "mirror"),
		Username:       os.Getenv("REGISTRY_USERNAME"),
		Password:       os.Getenv("REGISTRY_PASSWORD"),
		PlainHTTP:      os.Getenv("REGISTRY_PLAIN_HTTP") == "true",
		Insecure:       os.Getenv("REGISTRY_INSECURE") == "true",
		PublicRegistry: strings.TrimSuffix(trimScheme(os.Getenv("PUBLIC_REGISTRY")), "/"),
		PublicURL:      strings.TrimSuffix(os.Getenv("PUBLIC_URL"), "/"),
		PublicPort:     strings.TrimSpace(os.Getenv("REGISTRY_PORT")),
		Workers:        envInt("WORKERS", 2),
		KeepJobs:       envInt("KEEP_JOBS", 500),
		Version:        version,
	}
	c.JobTimeout = time.Duration(envInt("JOB_TIMEOUT_HOURS", 6)) * time.Hour
	// 前面有 HTTPS 反向代理时写 PUBLIC_REGISTRY=https://hub.example.com：推送仍走内部 HTTP，客户端用 HTTPS
	switch pr := strings.ToLower(strings.TrimSpace(os.Getenv("PUBLIC_REGISTRY"))); {
	case strings.HasPrefix(pr, "https://"):
		c.PublicPlain = false
	case strings.HasPrefix(pr, "http://"):
		c.PublicPlain = true
	default:
		c.PublicPlain = c.PlainHTTP
	}
	if c.Registry == "" {
		return nil, errors.New("缺少 REGISTRY（目标镜像仓库地址，如 registry:5000）")
	}
	if !hostRE.MatchString(c.Registry) {
		return nil, fmt.Errorf("REGISTRY 不合法：%q（只写域名[:端口]，命名空间写在 NAMESPACE）", c.Registry)
	}
	if !nsRE.MatchString(c.Namespace) {
		return nil, fmt.Errorf("NAMESPACE 不合法：%q", c.Namespace)
	}
	if c.PublicRegistry != "" && !hostRE.MatchString(c.PublicRegistry) {
		return nil, fmt.Errorf("PUBLIC_REGISTRY 不合法：%q", c.PublicRegistry)
	}
	if c.PublicURL != "" && !strings.HasPrefix(c.PublicURL, "http://") && !strings.HasPrefix(c.PublicURL, "https://") {
		return nil, fmt.Errorf("PUBLIC_URL 需要以 http:// 或 https:// 开头：%q", c.PublicURL)
	}
	if _, err := strconv.Atoi(c.PublicPort); c.PublicPort != "" && err != nil {
		return nil, fmt.Errorf("REGISTRY_PORT 不合法：%q", c.PublicPort)
	}
	if c.Workers < 1 || c.Workers > 16 {
		return nil, errors.New("WORKERS 应在 1 到 16 之间")
	}
	// 华为云 SWR：没有单独配置登录凭据时由 AK/SK 计算（与 GitHub 工作流的 swr-login.sh 相同）
	if c.Username == "" && c.IsSWR() {
		if ak, sk := os.Getenv("HW_AK"), os.Getenv("HW_SK"); ak != "" && sk != "" {
			c.Username, c.Password = swrLogin(c.Registry, ak, sk)
		}
	}
	return c, nil
}

// IsSWR 判断目标是否为华为云 SWR（只有 SWR 需要调用管理接口把仓库设为公开）。
func (c *Config) IsSWR() bool {
	return strings.HasPrefix(c.Registry, "swr.") && strings.HasSuffix(c.Registry, ".myhuaweicloud.com")
}

// swrLogin 计算 SWR 长期登录凭据：用户名 <区域>@<AK>，密码 HMAC-SHA256(SK, AK) 的十六进制。
func swrLogin(registry, ak, sk string) (user, pass string) {
	region := "cn-east-3"
	if parts := strings.Split(registry, "."); len(parts) > 2 {
		region = parts[1]
	}
	m := hmac.New(sha256.New, []byte(sk))
	m.Write([]byte(ak))
	return region + "@" + ak, hex.EncodeToString(m.Sum(nil))
}

// publicRegistry 返回客户端拉取用的仓库地址。
// 未配置 PUBLIC_REGISTRY 且 REGISTRY 是 compose 内部服务名（如 registry:5000）时，
// 用浏览器 / 客户端访问本服务所用的主机名加上仓库端口，例如访问 http://192.168.1.10:8080 → 192.168.1.10:5000。
func (c *Config) publicRegistry(reqHost string) string {
	if c.PublicRegistry != "" {
		return c.PublicRegistry
	}
	host, port, err := net.SplitHostPort(c.Registry)
	if err != nil || strings.Contains(host, ".") || host == "localhost" {
		return c.Registry
	}
	if c.PublicPort != "" { // compose 对外发布的端口（REGISTRY_PORT）可能与容器内不同
		port = c.PublicPort
	}
	h := reqHost
	if hh, _, err := net.SplitHostPort(reqHost); err == nil {
		h = hh
	}
	h = strings.Trim(h, "[]")
	if h == "" || !hostRE.MatchString(h) && net.ParseIP(h) == nil {
		return c.Registry
	}
	return net.JoinHostPort(h, port)
}

// mirror 返回客户端 --mirror 的写法：[http://]<地址>/<命名空间>
func (c *Config) mirror(reqHost string) string {
	m := c.publicRegistry(reqHost) + "/" + c.Namespace
	if c.PublicPlain {
		m = "http://" + m
	}
	return m
}

func (c *Config) jobsDir() string { return filepath.Join(c.DataDir, "jobs") }

func env(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

func envInt(k string, def int) int {
	if n, err := strconv.Atoi(strings.TrimSpace(os.Getenv(k))); err == nil {
		return n
	}
	return def
}

func trimScheme(s string) string {
	s = strings.TrimSpace(s)
	return strings.TrimPrefix(strings.TrimPrefix(s, "https://"), "http://")
}
