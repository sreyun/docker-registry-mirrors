package server

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/sreyun/docker-registry-mirrors/internal/targets"
)

// prepareTargets 在任务开始前准备全部启用的目标：凭据写入 DOCKER_CONFIG、HTTP / 自签名仓库写入 registries.conf、
// 确认 Harbor 项目存在（不存在时创建）。失败只写日志：复制到该目标时会报出具体原因。
func (r *Runner) prepareTargets(ctx context.Context, set targets.Set, logw io.Writer) {
	r.prepMu.Lock()
	defer r.prepMu.Unlock()
	enabled := set.Enabled()
	if err := targets.WriteAuth(filepath.Join(r.authDir, "config.json"), enabled); err != nil {
		fmt.Fprintf(logw, "写入仓库凭据失败：%v\n", err)
	}
	if err := r.writeRegistriesConf(set); err != nil {
		fmt.Fprintf(logw, "写入 registries.conf 失败：%v\n", err)
	}
	for _, t := range enabled {
		if t.Type != targets.TypeHarbor {
			continue
		}
		key := t.Registry + "/" + t.HarborProject()
		if r.harborOK[key] {
			continue
		}
		created, err := targets.EnsureHarborProject(ctx, t)
		switch {
		case err != nil:
			fmt.Fprintf(logw, "%s：%v\n", t.Name, err)
		case created:
			fmt.Fprintf(logw, "%s：已创建 Harbor 项目 %s\n", t.Name, t.HarborProject())
			r.harborOK[key] = true
		default:
			r.harborOK[key] = true
		}
	}
}

// writeRegistriesConf 生成 skopeo 使用的 registries.conf：HTTP / 自签名证书的目标仓库标为 insecure，
// 并按 DOCKERHUB_MIRROR 配置 Docker Hub 镜像源。
func (r *Runner) writeRegistriesConf(set targets.Set) error {
	if err := os.MkdirAll(filepath.Dir(r.regConf), 0o755); err != nil {
		return err
	}
	var b strings.Builder
	b.WriteString("# 由 swr-mirror serve 生成，每个任务开始时按目标仓库配置重写\nunqualified-search-registries = [\"docker.io\"]\n")
	for _, t := range set.Enabled() {
		if t.PlainHTTP || t.Insecure {
			fmt.Fprintf(&b, "\n[[registry]]\nlocation = %q\ninsecure = true\n", t.Registry)
		}
	}
	if m := strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(os.Getenv("DOCKERHUB_MIRROR")), "https://"), "http://"), "/"); m != "" {
		if !hostRE.MatchString(strings.SplitN(m, "/", 2)[0]) {
			return fmt.Errorf("DOCKERHUB_MIRROR 不合法：%q", m)
		}
		fmt.Fprintf(&b, "\n[[registry]]\nprefix = \"docker.io\"\nlocation = \"docker.io\"\n\n[[registry.mirror]]\nlocation = %q\n", m)
	}
	tmp := r.regConf + ".tmp"
	if err := os.WriteFile(tmp, []byte(b.String()), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, r.regConf)
}

// jobTmp 返回任务的临时目录（TMPDIR）。
func (r *Runner) jobTmp(id int) string {
	return filepath.Join(r.cfg.DataDir, "tmp", fmt.Sprintf("job-%d", id))
}

// targetHosts 返回内网目标仓库的主机名（逗号分隔），加入 NO_PROXY：compose 内部服务名、IP、HTTP / 自签名证书的仓库。
// 云厂商的仓库按用户自己的代理设置访问。
func (r *Runner) targetHosts() string {
	var hosts []string
	for _, t := range r.targets.Get().Enabled() {
		h := hostOnly(t.Registry)
		if t.PlainHTTP || t.Insecure || !strings.Contains(h, ".") || net.ParseIP(h) != nil {
			hosts = append(hosts, h)
		}
	}
	return strings.Join(hosts, ",")
}

// targetEnv 判断环境变量是否属于目标仓库配置：由同步服务按网页上的配置重新设置，不沿用 .env 中的值。
func targetEnv(k string) bool {
	switch k {
	case "REGISTRY", "NAMESPACE", "PUBLIC_REGISTRY", "HW_AK", "HW_SK", "AK", "SK", "SYNC_TARGETS":
		return true
	}
	for _, p := range []string{"REGISTRY_", "EXTRA_", "TARGET_", "SYNC_TARGETS_", "PUBLIC_PLAIN"} {
		if strings.HasPrefix(k, p) {
			return true
		}
	}
	return false
}

// hostOf 返回 http://host:port 中的 host:port。
func hostOf(origin string) string {
	if u, err := url.Parse(origin); err == nil {
		return u.Host
	}
	return ""
}
