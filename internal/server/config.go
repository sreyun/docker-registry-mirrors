// Package server 是私有化部署的同步服务（swr-mirror serve）：
// 用 Web 页面 / HTTP API 代替 GitHub Issue 与 Actions，任务排队后调用与 GitHub 工作流相同的同步脚本
// （.github/scripts/sync-*.sh），同步到网页上配置的目标仓库：自带的 registry:2、华为云 SWR、阿里云 ACR、
// 腾讯云 TCR、Harbor 等，可以同时同步到多个。
package server

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sreyun/docker-registry-mirrors/internal/targets"
)

// Config 来自环境变量（docker-compose 的 .env）。目标仓库在网页上管理，见 targetStore。
type Config struct {
	Listen       string // 监听地址，默认 :8080
	DataDir      string // 任务记录、日志、目标仓库配置、临时文件
	ScriptsDir   string // 同步脚本目录（镜像内为 /opt/swr-mirror/scripts）
	ToolsDir     string // 客户端脚本（hf-pull.sh 等），在 /tools/ 下提供
	DownloadsDir string // 各平台 swr-mirror 命令行工具，在 /dl/ 下提供
	AdminToken   string // 管理令牌：所有操作，包括管理目标仓库
	SubmitToken  string // 提交令牌（可选）：只能提交、重试、取消同步，发给命令行用户
	ReadAuth     bool   // true 时查看任务与清单也需要令牌
	PublicURL    string // 本服务对外地址；为空时按请求的 Host 推算
	PublicPort   string // 推算自带仓库的客户端地址时使用的端口（compose 的 REGISTRY_PORT）

	Workers    int
	JobTimeout time.Duration
	KeepJobs   int
	Version    string
}

var hostRE = regexp.MustCompile(`^[A-Za-z0-9.-]+(:[0-9]{1,5})?$`)

// LoadConfig 读取并校验配置。
func LoadConfig(version string) (*Config, error) {
	c := &Config{
		Listen:       env("LISTEN", ":8080"),
		DataDir:      env("DATA_DIR", "/data"),
		ScriptsDir:   env("SCRIPTS_DIR", "/opt/swr-mirror/scripts"),
		ToolsDir:     env("TOOLS_DIR", "/opt/swr-mirror/tools"),
		DownloadsDir: env("DOWNLOADS_DIR", "/opt/swr-mirror/dl"),
		AdminToken:   os.Getenv("ADMIN_TOKEN"),
		SubmitToken:  strings.TrimSpace(os.Getenv("SUBMIT_TOKEN")),
		ReadAuth:     os.Getenv("READ_AUTH") == "true",
		PublicURL:    strings.TrimSuffix(os.Getenv("PUBLIC_URL"), "/"),
		PublicPort:   strings.TrimSpace(os.Getenv("REGISTRY_PORT")),
		Workers:      envInt("WORKERS", 2),
		KeepJobs:     envInt("KEEP_JOBS", 500),
		Version:      version,
	}
	c.JobTimeout = time.Duration(envInt("JOB_TIMEOUT_HOURS", 6)) * time.Hour
	if c.PublicURL != "" && !strings.HasPrefix(c.PublicURL, "http://") && !strings.HasPrefix(c.PublicURL, "https://") {
		return nil, fmt.Errorf("PUBLIC_URL 需要以 http:// 或 https:// 开头：%q", c.PublicURL)
	}
	if _, err := strconv.Atoi(c.PublicPort); c.PublicPort != "" && err != nil {
		return nil, fmt.Errorf("REGISTRY_PORT 不合法：%q", c.PublicPort)
	}
	if c.SubmitToken != "" && len(c.SubmitToken) < 16 {
		return nil, errors.New("SUBMIT_TOKEN 至少 16 个字符")
	}
	if c.Workers < 1 || c.Workers > 16 {
		return nil, errors.New("WORKERS 应在 1 到 16 之间")
	}
	return c, nil
}

func (c *Config) jobsDir() string     { return filepath.Join(c.DataDir, "jobs") }
func (c *Config) targetsFile() string { return filepath.Join(c.DataDir, "targets.json") }

// clientRegistry 返回目标 t 的客户端拉取地址（不带协议）与是否走 HTTP。
// 目标配置了客户端地址时直接使用；目标是 compose 内部服务名（如 registry:5000）时，
// 用浏览器 / 客户端访问本服务所用的主机名加上仓库端口，例如访问 http://192.168.1.10:8080 → 192.168.1.10:5000。
func (c *Config) clientRegistry(t targets.Target, reqHost string) (string, bool) {
	if t.PublicRegistry != "" {
		return t.ClientRegistry()
	}
	host, port, err := net.SplitHostPort(t.Registry)
	if err != nil || strings.Contains(host, ".") || host == "localhost" {
		return t.Registry, t.PlainHTTP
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
		return t.Registry, t.PlainHTTP
	}
	return net.JoinHostPort(h, port), t.PlainHTTP
}

// mirror 返回客户端 --mirror 的写法：[http://]<地址>/<命名空间>
func (c *Config) mirror(t targets.Target, reqHost string) string {
	host, plain := c.clientRegistry(t, reqHost)
	m := host + "/" + t.Namespace
	if plain {
		m = "http://" + m
	}
	return m
}

// targetStore 保存网页上配置的目标仓库（<DATA_DIR>/targets.json，0600）。
// 首次启动时从 .env 的 REGISTRY / NAMESPACE / EXTRA_* 等变量导入，之后以网页上的配置为准。
type targetStore struct {
	path string
	mu   sync.Mutex
	set  targets.Set
}

func openTargets(path string) (*targetStore, error) {
	s := &targetStore{path: path}
	set, err := targets.LoadFile(path)
	switch {
	case err == nil:
		s.set = set
	case errors.Is(err, os.ErrNotExist):
		set, err := targets.FromEnv()
		if err != nil {
			return nil, fmt.Errorf("从环境变量导入目标仓库失败：%w", err)
		}
		s.set = set
		if len(set.Targets) > 0 {
			if err := set.Save(path); err != nil {
				return nil, err
			}
		}
	default:
		return nil, fmt.Errorf("读取目标仓库配置 %s 失败：%w", path, err)
	}
	return s, nil
}

// Get 返回当前配置的副本。
func (s *targetStore) Get() targets.Set {
	s.mu.Lock()
	defer s.mu.Unlock()
	return targets.Set{Targets: append([]targets.Target(nil), s.set.Targets...)}
}

// Update 在锁内修改配置，校验通过后保存。
func (s *targetStore) Update(fn func(*targets.Set) error) (targets.Set, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := targets.Set{Targets: append([]targets.Target(nil), s.set.Targets...)}
	if err := fn(&next); err != nil {
		return targets.Set{}, err
	}
	if err := next.Prepare(); err != nil {
		return targets.Set{}, err
	}
	if err := next.Save(s.path); err != nil {
		return targets.Set{}, err
	}
	s.set = next
	return next, nil
}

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
