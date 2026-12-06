package targets

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/sreyun/docker-registry-mirrors/internal/huaweicloud"
)

// ---------- 登录凭据 ----------

var authMu sync.Mutex

// DockerConfigPath 返回 docker 格式凭据文件的位置（oras 读取 $DOCKER_CONFIG，skopeo 读取 REGISTRY_AUTH_FILE 或 ~/.docker）。
func DockerConfigPath() string {
	if p := os.Getenv("REGISTRY_AUTH_FILE"); p != "" {
		return p
	}
	if d := os.Getenv("DOCKER_CONFIG"); d != "" {
		return filepath.Join(d, "config.json")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".docker", "config.json")
}

// WriteAuth 把各目标的登录凭据合并写入 docker 格式的 config.json（保留文件中已有的其他内容），权限 0600。
func WriteAuth(path string, ts []Target) error {
	authMu.Lock()
	defer authMu.Unlock()
	cfg := map[string]any{}
	if b, err := os.ReadFile(path); err == nil && len(bytes.TrimSpace(b)) > 0 {
		if err := json.Unmarshal(b, &cfg); err != nil {
			return fmt.Errorf("无法解析 %s：%w", path, err)
		}
	}
	auths, _ := cfg["auths"].(map[string]any)
	if auths == nil {
		auths = map[string]any{}
	}
	for _, t := range ts {
		user, pass := t.Credentials()
		if user == "" {
			continue
		}
		auths[t.Registry] = map[string]string{"auth": base64.StdEncoding.EncodeToString([]byte(user + ":" + pass))}
	}
	cfg["auths"] = auths
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ---------- HTTP ----------

func (t *Target) baseURL() string {
	if t.PlainHTTP {
		return "http://" + t.Registry
	}
	return "https://" + t.Registry
}

func (t *Target) httpClient() *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.ResponseHeaderTimeout = 30 * time.Second
	if t.Insecure {
		tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // 用户明确配置了自签名证书
	}
	return &http.Client{Transport: tr, Timeout: 60 * time.Second}
}

// ---------- Harbor ----------

// HarborProject 返回命名空间对应的 Harbor 项目名（第一段；其余部分是仓库名前缀）。
func (t *Target) HarborProject() string { return strings.SplitN(t.Namespace, "/", 2)[0] }

// EnsureHarborProject 确认 Harbor 项目存在，不存在时创建（Public 决定是否公开）。
// robot 账号通常没有创建项目的权限，此时返回提示，需要在 Harbor 中手动创建。
func EnsureHarborProject(ctx context.Context, t Target) (created bool, err error) {
	if t.Type != TypeHarbor {
		return false, nil
	}
	user, pass := t.Credentials()
	c := t.httpClient()
	proj := t.HarborProject()
	req, _ := http.NewRequestWithContext(ctx, http.MethodHead, t.baseURL()+"/api/v2.0/projects?project_name="+url.QueryEscape(proj), nil)
	if user != "" {
		req.SetBasicAuth(user, pass)
	}
	resp, err := c.Do(req)
	if err != nil {
		return false, fmt.Errorf("无法访问 Harbor 接口：%w", err)
	}
	resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		return false, nil
	case http.StatusNotFound:
	case http.StatusUnauthorized:
		return false, errors.New("Harbor 登录失败，请检查用户名和密码")
	default:
		return false, fmt.Errorf("查询 Harbor 项目失败：HTTP %d", resp.StatusCode)
	}
	public := "false"
	if t.Public {
		public = "true"
	}
	body, _ := json.Marshal(map[string]any{"project_name": proj, "metadata": map[string]string{"public": public}})
	req, _ = http.NewRequestWithContext(ctx, http.MethodPost, t.baseURL()+"/api/v2.0/projects", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if user != "" {
		req.SetBasicAuth(user, pass)
	}
	resp, err = c.Do(req)
	if err != nil {
		return false, fmt.Errorf("创建 Harbor 项目失败：%w", err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusCreated:
		return true, nil
	case http.StatusConflict:
		return false, nil
	case http.StatusUnauthorized, http.StatusForbidden:
		return false, fmt.Errorf("Harbor 项目 %s 不存在，当前账号也没有创建项目的权限（robot 账号请先在 Harbor 中创建项目）", proj)
	}
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 500))
	return false, fmt.Errorf("创建 Harbor 项目失败：HTTP %d %s", resp.StatusCode, strings.TrimSpace(string(msg)))
}

// ---------- 设为公开 ----------

// Publish 把同步的仓库设为公开（只有华为云 SWR 需要调用接口），返回一句说明；不需要处理时返回空串。
func Publish(ctx context.Context, t Target, repo string) (string, error) {
	if t.Type != TypeHuawei || !t.Public {
		return "", nil
	}
	if t.AK == "" || t.SK == "" {
		return "", errors.New("没有配置 AK/SK，无法设为公开")
	}
	c, err := huaweicloud.New(t.AK, t.SK, t.Registry)
	if err != nil {
		return "", err
	}
	return "已设为公开", c.SetPublic(ctx, t.Namespace, repo)
}

// ---------- 复制到其他目标 ----------

// Copy 用 oras copy 把主目标中的内容原样复制到目标 t（摘要不变），返回目标完整引用。
// srcFlags 是读取源所需的参数（主目标是 HTTP / 自签名证书时为 --from-plain-http / --from-insecure）。
func Copy(ctx context.Context, src string, srcFlags []string, t Target, path, ref string) (string, error) {
	if !ValidPath(path) || !ValidRef(ref) {
		return "", fmt.Errorf("路径或标签不合法：%s %s", path, ref)
	}
	dest := t.Ref(path, ref)
	args := append([]string{"copy"}, srcFlags...)
	if t.PlainHTTP {
		args = append(args, "--to-plain-http")
	} else if t.Insecure {
		args = append(args, "--to-insecure")
	}
	args = append(args, src, dest)
	ctx, cancel := context.WithTimeout(ctx, 120*time.Minute)
	defer cancel()
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, "oras", args...)
	cmd.Stdout, cmd.Stderr = io.Discard, &stderr
	if err := cmd.Run(); err != nil {
		return dest, errors.New(firstErrorLine(stderr.String(), err))
	}
	return dest, nil
}

var errLineRE = regexp.MustCompile(`(?i)error|denied|unauthorized|not found|forbidden|timeout`)

func firstErrorLine(s string, err error) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	for _, l := range lines {
		if errLineRE.MatchString(l) {
			return clip(strings.TrimSpace(l), 300)
		}
	}
	if len(lines) > 0 && lines[len(lines)-1] != "" {
		return clip(lines[len(lines)-1], 300)
	}
	return err.Error()
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

// ---------- 测试连接 ----------

// Check 是测试连接的一项结果。
type Check struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Warn   bool   `json:"warn,omitempty"` // 无法确认或只是提示
	Detail string `json:"detail"`
}

// Test 检查仓库是否可访问、能否登录、是否有推送权限，以及各类型的特殊要求。
func Test(ctx context.Context, t Target) []Check {
	var out []Check
	c := t.httpClient()
	user, pass := t.Credentials()

	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, t.baseURL()+"/v2/", nil)
	resp, err := c.Do(req)
	if err != nil {
		return append(out, Check{Name: "访问仓库", Detail: clip(err.Error(), 300)})
	}
	resp.Body.Close()
	challenge := resp.Header.Get("WWW-Authenticate")
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusUnauthorized {
		return append(out, Check{Name: "访问仓库", Detail: fmt.Sprintf("/v2/ 返回 HTTP %d，地址可能不是镜像仓库", resp.StatusCode)})
	}
	out = append(out, Check{Name: "访问仓库", OK: true, Detail: t.baseURL()})

	repo := t.Namespace + "/" + t.Repo("swr-mirror-check/test")
	switch {
	case resp.StatusCode == http.StatusOK:
		out = append(out, Check{Name: "登录", OK: true, Detail: "仓库不需要认证"})
	case user == "":
		out = append(out, Check{Name: "登录", Detail: "仓库需要认证，请填写用户名和密码" + map[bool]string{true: "（或 AK/SK）", false: ""}[t.Type == TypeHuawei]})
	case strings.HasPrefix(strings.ToLower(challenge), "basic"):
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, t.baseURL()+"/v2/", nil)
		req.SetBasicAuth(user, pass)
		r, err := c.Do(req)
		if err == nil {
			r.Body.Close()
		}
		if err != nil || r.StatusCode != http.StatusOK {
			out = append(out, Check{Name: "登录", Detail: "用户名或密码不正确"})
		} else {
			out = append(out, Check{Name: "登录", OK: true, Detail: "Basic 认证成功"})
		}
	default:
		out = append(out, bearerCheck(ctx, c, challenge, user, pass, repo)...)
	}

	switch t.Type {
	case TypeHarbor:
		proj := t.HarborProject()
		req, _ := http.NewRequestWithContext(ctx, http.MethodHead, t.baseURL()+"/api/v2.0/projects?project_name="+url.QueryEscape(proj), nil)
		if user != "" {
			req.SetBasicAuth(user, pass)
		}
		if r, err := c.Do(req); err != nil {
			out = append(out, Check{Name: "Harbor 项目", Warn: true, Detail: "无法访问 Harbor 接口：" + clip(err.Error(), 200)})
		} else {
			r.Body.Close()
			switch r.StatusCode {
			case http.StatusOK:
				out = append(out, Check{Name: "Harbor 项目", OK: true, Detail: "项目 " + proj + " 已存在"})
			case http.StatusNotFound:
				out = append(out, Check{Name: "Harbor 项目", Warn: true, Detail: "项目 " + proj + " 不存在，首次同步时会尝试自动创建（需要创建项目的权限）"})
			default:
				out = append(out, Check{Name: "Harbor 项目", Warn: true, Detail: fmt.Sprintf("查询项目返回 HTTP %d", r.StatusCode)})
			}
		}
	case TypeHuawei:
		if t.Public && (t.AK == "" || t.SK == "") {
			out = append(out, Check{Name: "设为公开", Warn: true, Detail: "没有填写 AK/SK，同步的仓库无法自动设为公开"})
		} else if t.Public {
			out = append(out, Check{Name: "设为公开", OK: true, Detail: "同步后自动设为公开"})
		}
	case TypeAliyun, TypeTencent:
		out = append(out, Check{Name: "提示", Warn: true, Detail: "仓库是否公开由命名空间设置决定（控制台把命名空间的默认仓库类型设为公开，并开启自动创建仓库）；个人版请使用 flat 布局"})
	}
	if t.Layout == LayoutFlat {
		out = append(out, Check{Name: "路径布局", OK: true, Detail: "flat：docker.io/library/nginx 存为 " + t.Namespace + "/" + Flat("docker.io/library/nginx")})
	}
	return out
}

// bearerCheck 按 Bearer challenge 带凭据申请 push 权限的 token；token 是 JWT 时检查其中是否包含 push。
func bearerCheck(ctx context.Context, c *http.Client, challenge, user, pass, repo string) []Check {
	params := map[string]string{}
	for _, m := range regexp.MustCompile(`(\w+)="([^"]*)"`).FindAllStringSubmatch(challenge, -1) {
		params[strings.ToLower(m[1])] = m[2]
	}
	realm, err := url.Parse(params["realm"])
	if err != nil || realm.Host == "" {
		return []Check{{Name: "登录", Warn: true, Detail: "无法解析认证地址：" + clip(challenge, 200)}}
	}
	q := realm.Query()
	if s := params["service"]; s != "" {
		q.Set("service", s)
	}
	q.Set("scope", "repository:"+repo+":push,pull")
	realm.RawQuery = q.Encode()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, realm.String(), nil)
	req.SetBasicAuth(user, pass)
	resp, err := c.Do(req)
	if err != nil {
		return []Check{{Name: "登录", Detail: "认证服务无法访问：" + clip(err.Error(), 200)}}
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return []Check{{Name: "登录", Detail: "用户名或密码不正确"}}
	}
	if resp.StatusCode != http.StatusOK {
		return []Check{{Name: "登录", Detail: fmt.Sprintf("认证服务返回 HTTP %d", resp.StatusCode)}}
	}
	var body struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body)
	tok := body.Token
	if tok == "" {
		tok = body.AccessToken
	}
	out := []Check{{Name: "登录", OK: true, Detail: "认证成功"}}
	if push, ok := jwtHasPush(tok); ok {
		if push {
			out = append(out, Check{Name: "推送权限", OK: true, Detail: "有推送权限"})
		} else {
			out = append(out, Check{Name: "推送权限", Detail: "账号没有该命名空间的推送权限（或命名空间不存在）"})
		}
	} else {
		out = append(out, Check{Name: "推送权限", Warn: true, Detail: "无法从令牌判断，首次同步时确认"})
	}
	return out
}

// jwtHasPush 解析 Docker Registry token（JWT）的 access 声明。
func jwtHasPush(tok string) (push, ok bool) {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return false, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return false, false
	}
	var claims struct {
		Access []struct {
			Actions []string `json:"actions"`
		} `json:"access"`
	}
	if json.Unmarshal(raw, &claims) != nil || claims.Access == nil {
		return false, false
	}
	for _, a := range claims.Access {
		for _, act := range a.Actions {
			if act == "push" || act == "*" {
				return true, true
			}
		}
	}
	return false, true
}
