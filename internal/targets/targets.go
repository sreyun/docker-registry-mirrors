// Package targets 描述同步的目标镜像仓库：华为云 SWR、阿里云 ACR、腾讯云 TCR、Harbor 以及任意 OCI 仓库。
//
// 可以配置多个目标：第一个启用的目标是主目标（从海外拉取后推送到这里），其余目标从主目标原样复制，
// 海外流量只走一次，摘要保持不变。配置来源（按优先级）：
//
//	SYNC_TARGETS_FILE  JSON 文件（私有化同步服务在网页上管理）
//	SYNC_TARGETS       JSON 字符串（GitHub 版的仓库密钥）
//	旧的环境变量        REGISTRY / NAMESPACE / HW_AK … 与 EXTRA_*（保持兼容）
package targets

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// 目标类型
const (
	TypeHuawei  = "huawei"  // 华为云 SWR
	TypeAliyun  = "aliyun"  // 阿里云 ACR（个人版 / 企业版）
	TypeTencent = "tencent" // 腾讯云 TCR（个人版 / 企业版）
	TypeHarbor  = "harbor"
	TypeGeneric = "generic" // registry:2 等标准 OCI 仓库
)

// 路径布局
const (
	LayoutNested = "nested" // 保留多级路径：<命名空间>/docker.io/library/nginx
	LayoutFlat   = "flat"   // 压平成一级：<命名空间>/docker.io_library_nginx（阿里云、腾讯云个人版不支持多级仓库名）
)

// TypeNames 是各类型的中文名称。
var TypeNames = map[string]string{
	TypeHuawei: "华为云 SWR", TypeAliyun: "阿里云 ACR", TypeTencent: "腾讯云 TCR", TypeHarbor: "Harbor", TypeGeneric: "通用仓库",
}

// Target 是一个目标镜像仓库。
type Target struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Type      string `json:"type"`
	Registry  string `json:"registry"`  // 域名[:端口]
	Namespace string `json:"namespace"` // 命名空间 / 组织 / 项目
	Username  string `json:"username,omitempty"`
	Password  string `json:"password,omitempty"`
	AK        string `json:"ak,omitempty"` // 华为云：可以只填 AK/SK，登录密码由 AK/SK 计算，并用于把仓库设为公开
	SK        string `json:"sk,omitempty"`
	Layout    string `json:"layout"`
	PlainHTTP bool   `json:"plain_http,omitempty"`
	Insecure  bool   `json:"insecure,omitempty"` // 自签名证书
	// Public：华为云把同步的仓库设为公开；Harbor 自动创建项目时设为公开项目。
	// 阿里云、腾讯云的公开与否由命名空间设置决定。
	Public bool `json:"public"`
	// PublicRegistry：客户端拉取用的地址（反向代理、域名），可以带 https:// 或 http://；为空时同 Registry。
	PublicRegistry string `json:"public_registry,omitempty"`
	Disabled       bool   `json:"disabled,omitempty"`
}

var (
	hostRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?(:[0-9]{1,5})?$`)
	// 命名空间：与 Docker 仓库名的路径段规则一致（分隔符 . _ __ 与连续的 -）
	nsRE = regexp.MustCompile(`^[a-z0-9]+((\.|_|__|-+)[a-z0-9]+)*(/[a-z0-9]+((\.|_|__|-+)[a-z0-9]+)*)*$`)
	// 客户端地址：域名[:端口]，或 [IPv6][:端口]
	publicHostRE = regexp.MustCompile(`^([a-z0-9]([a-z0-9.-]*[a-z0-9])?|\[[0-9a-f:.]+\])(:[0-9]{1,5})?$`)
	// 逻辑路径只用于拼接参数：放宽到 Docker 允许的全部字符（含 __、--、域名端口），只排除会被当成选项或越级的写法
	pathRE     = regexp.MustCompile(`^[a-z0-9][a-z0-9._:/-]{0,254}$`)
	hashTailRE = regexp.MustCompile(`-[0-9a-f]{16}$`)
	idRE       = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
	refRE      = regexp.MustCompile(`^([A-Za-z0-9_][A-Za-z0-9_.-]{0,127}|sha256:[a-f0-9]{64})$`)
	akRE       = regexp.MustCompile(`^[A-Za-z0-9]{8,128}$`)
)

// DetectType 按仓库地址猜测类型。
func DetectType(registry string) string {
	h := strings.ToLower(hostOnly(registry))
	switch {
	case strings.HasPrefix(h, "swr.") && strings.HasSuffix(h, ".myhuaweicloud.com"):
		return TypeHuawei
	case strings.HasSuffix(h, ".aliyuncs.com"):
		return TypeAliyun
	case h == "ccr.ccs.tencentyun.com" || strings.HasSuffix(h, ".tencentcloudcr.com") || strings.HasSuffix(h, ".tencentyun.com"):
		return TypeTencent
	}
	return TypeGeneric
}

// DefaultLayout：阿里云、腾讯云默认压平（个人版不支持多级仓库名，企业版可改为 nested）。
func DefaultLayout(typ string) string {
	if typ == TypeAliyun || typ == TypeTencent {
		return LayoutFlat
	}
	return LayoutNested
}

// Normalize 去掉空白与协议前缀，补全类型、布局、名称等默认值。
func (t *Target) Normalize() {
	t.Name = strings.TrimSpace(t.Name)
	t.Type = strings.ToLower(strings.TrimSpace(t.Type))
	r := strings.ToLower(strings.TrimSpace(t.Registry))
	if strings.HasPrefix(r, "http://") {
		t.PlainHTTP = true
	}
	t.Registry = strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(r, "https://"), "http://"), "/")
	t.Namespace = strings.Trim(strings.ToLower(strings.TrimSpace(t.Namespace)), "/")
	t.Username = strings.TrimSpace(t.Username)
	t.AK, t.SK = strings.TrimSpace(t.AK), strings.TrimSpace(t.SK)
	t.PublicRegistry = strings.TrimSuffix(strings.TrimSpace(t.PublicRegistry), "/")
	if t.Type == "" {
		t.Type = DetectType(t.Registry)
	}
	t.Layout = strings.ToLower(strings.TrimSpace(t.Layout))
	if t.Layout == "" {
		t.Layout = DefaultLayout(t.Type)
	}
	if t.Name == "" {
		t.Name = TypeNames[t.Type]
		if t.Name == "" {
			t.Name = t.Registry
		}
	}
	t.ID = strings.ToLower(strings.TrimSpace(t.ID))
}

// Validate 校验配置；所有字段都会出现在命令行参数或路径中，只接受安全字符。
func (t *Target) Validate() error {
	if _, ok := TypeNames[t.Type]; !ok {
		return fmt.Errorf("类型只能是 huawei、aliyun、tencent、harbor、generic：%q", t.Type)
	}
	if !hostRE.MatchString(t.Registry) {
		return fmt.Errorf("仓库地址不合法：%q（只写域名[:端口]，命名空间单独填写）", t.Registry)
	}
	if !nsRE.MatchString(t.Namespace) {
		return fmt.Errorf("命名空间不合法：%q（小写字母、数字，分隔符 . _ __ -）", t.Namespace)
	}
	if t.Layout != LayoutNested && t.Layout != LayoutFlat {
		return fmt.Errorf("路径布局只能是 nested 或 flat：%q", t.Layout)
	}
	if t.ID != "" && !idRE.MatchString(t.ID) {
		return fmt.Errorf("ID 不合法：%q", t.ID)
	}
	if len([]rune(t.Name)) > 60 || strings.ContainsAny(t.Name, "\n\r\t`") {
		return errors.New("名称不能超过 60 个字符，且不能包含换行、反引号")
	}
	if strings.ContainsAny(t.Username, " \n\r\t") || strings.ContainsAny(t.Password, "\n\r") {
		return errors.New("用户名不能包含空白，密码不能包含换行")
	}
	if (t.AK != "" || t.SK != "") && (!akRE.MatchString(t.AK) || !akRE.MatchString(t.SK)) {
		return errors.New("AK / SK 格式不正确")
	}
	if t.PublicRegistry != "" && !publicHostRE.MatchString(strings.ToLower(trimScheme(t.PublicRegistry))) {
		return fmt.Errorf("客户端地址不合法：%q", t.PublicRegistry)
	}
	return nil
}

// Label 返回用于展示的名称，如「阿里云杭州（registry.cn-hangzhou.aliyuncs.com/myorg）」。
func (t *Target) Label() string { return fmt.Sprintf("%s（%s/%s）", t.Name, t.Registry, t.Namespace) }

// Repo 返回逻辑路径（如 docker.io/library/nginx、files/github.com/jqlang/jq）在命名空间下的仓库名。
func (t *Target) Repo(path string) string {
	if t.Layout == LayoutFlat {
		return Flat(path)
	}
	return path
}

// Ref 返回完整引用：<仓库地址>/<命名空间>/<仓库名>(:标签 | @sha256:摘要)。
func (t *Target) Ref(path, ref string) string {
	sep := ":"
	if strings.HasPrefix(ref, "sha256:") {
		sep = "@"
	}
	return t.Registry + "/" + t.Namespace + "/" + t.Repo(path) + sep + ref
}

// Flat 把多级路径压平成一级仓库名：/ 与 : 换成 _。
// 以下情况在末尾加上「-<路径 sha256 前 16 位>」保证不同路径不会得到同一个名字：
//   - 原路径本身含 _（否则 foo/bar_x 与 foo_bar/x 会撞名）
//   - 压平后的名字恰好以「-16 位十六进制」结尾（防止伪造成别的路径加哈希后的名字）
//   - 超过 64 个字符（个人版仓库名的长度上限），此时保留前 47 个字符
//
// 其余路径（绝大多数）只做替换，与之前的版本一致。客户端（swr-mirror、下载脚本）使用同样的规则，修改时必须同步。
func Flat(path string) string {
	r := strings.NewReplacer("/", "_", ":", "_").Replace(path)
	if len(r) > 64 || strings.Contains(path, "_") || hashTailRE.MatchString(r) {
		sum := sha256.Sum256([]byte(path))
		if len(r) > 47 {
			r = r[:47]
		}
		r += "-" + hex.EncodeToString(sum[:])[:16]
	}
	return r
}

// ValidPath / ValidRef 校验逻辑路径与标签（来自同步脚本的参数，已由脚本按 Docker 规则校验过；这里只防止注入与越级）。
func ValidPath(p string) bool {
	return pathRE.MatchString(p) && !strings.Contains(p, "..") && !strings.Contains(p, "//") && !strings.HasSuffix(p, "/")
}
func ValidRef(r string) bool { return refRE.MatchString(r) }

// Credentials 返回登录凭据：华为云只填了 AK/SK 时按 SWR 规则计算长期登录密码。
func (t *Target) Credentials() (user, pass string) {
	if t.Username != "" {
		return t.Username, t.Password
	}
	if t.Type == TypeHuawei && t.AK != "" && t.SK != "" {
		return SWRLogin(t.Registry, t.AK, t.SK)
	}
	return "", ""
}

// SWRLogin 计算 SWR 长期登录凭据：用户名 <区域>@<AK>，密码 HMAC-SHA256(SK, AK) 的十六进制。
func SWRLogin(registry, ak, sk string) (user, pass string) {
	region := "cn-east-3"
	if parts := strings.Split(hostOnly(registry), "."); len(parts) > 2 {
		region = parts[1]
	}
	m := hmac.New(sha256.New, []byte(sk))
	m.Write([]byte(ak))
	return region + "@" + ak, hex.EncodeToString(m.Sum(nil))
}

// ClientRegistry 返回客户端拉取用的仓库地址（不带协议）以及是否走 HTTP。
// PublicRegistry 写了 https:// / http:// 时以它为准，否则沿用目标本身的协议。
func (t *Target) ClientRegistry() (host string, plain bool) {
	p := strings.ToLower(t.PublicRegistry)
	switch {
	case p == "":
		return t.Registry, t.PlainHTTP
	case strings.HasPrefix(p, "https://"):
		return trimScheme(p), false
	case strings.HasPrefix(p, "http://"):
		return trimScheme(p), true
	}
	return p, t.PlainHTTP
}

// Set 是目标列表，顺序即优先级：第一个启用的是主目标。
type Set struct {
	Targets []Target `json:"targets"`
}

// Enabled 返回启用的目标。
func (s Set) Enabled() []Target {
	var out []Target
	for _, t := range s.Targets {
		if !t.Disabled {
			out = append(out, t)
		}
	}
	return out
}

// Primary 返回主目标。
func (s Set) Primary() (Target, bool) {
	e := s.Enabled()
	if len(e) == 0 {
		return Target{}, false
	}
	return e[0], true
}

// Extras 返回主目标之外的启用目标。
func (s Set) Extras() []Target {
	e := s.Enabled()
	if len(e) <= 1 {
		return nil
	}
	return e[1:]
}

// Prepare 规范化、校验并补全 ID（ID 唯一）。
func (s *Set) Prepare() error {
	seen := map[string]bool{}
	for i := range s.Targets {
		t := &s.Targets[i]
		t.Normalize()
		if err := t.Validate(); err != nil {
			return fmt.Errorf("目标「%s」：%w", t.Name, err)
		}
		if t.ID == "" {
			t.ID = makeID(t, seen)
		}
		if seen[t.ID] {
			return fmt.Errorf("目标 ID 重复：%s", t.ID)
		}
		seen[t.ID] = true
	}
	// 凭据按仓库地址保存（docker 凭据文件的限制）：同一个地址的启用目标必须使用同一个账号
	users := map[string]string{}
	for _, t := range s.Enabled() {
		u, p := t.Credentials()
		if prev, ok := users[t.Registry]; ok && prev != u+" "+p {
			return fmt.Errorf("目标「%s」：同一个仓库地址 %s 只能使用一个账号（请让这些目标使用相同的用户名和密码）", t.Name, t.Registry)
		}
		users[t.Registry] = u + " " + p
	}
	return nil
}

func makeID(t *Target, seen map[string]bool) string {
	base := t.Type
	for n := 1; ; n++ {
		id := base + "-" + strconv.Itoa(n)
		if !seen[id] {
			return id
		}
	}
}

// Parse 解析 JSON：可以是 {"targets":[...]}，也可以直接是数组。
func Parse(data []byte) (Set, error) {
	var s Set
	trim := strings.TrimSpace(string(data))
	if strings.HasPrefix(trim, "[") {
		if err := json.Unmarshal([]byte(trim), &s.Targets); err != nil {
			return s, fmt.Errorf("目标仓库配置不是有效的 JSON：%w", err)
		}
	} else if err := json.Unmarshal([]byte(trim), &s); err != nil {
		return s, fmt.Errorf("目标仓库配置不是有效的 JSON：%w", err)
	}
	return s, s.Prepare()
}

// LoadFile 读取配置文件；文件不存在时返回 os.ErrNotExist。
func LoadFile(path string) (Set, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Set{}, err
	}
	return Parse(b)
}

// Save 原子写入配置文件（0600：含密码）。
func (s Set) Save(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Load 按优先级读取：SYNC_TARGETS_FILE → SYNC_TARGETS → 旧的环境变量。
func Load() (Set, error) {
	if p := os.Getenv("SYNC_TARGETS_FILE"); p != "" {
		return LoadFile(p)
	}
	if j := strings.TrimSpace(os.Getenv("SYNC_TARGETS")); j != "" {
		return Parse([]byte(j))
	}
	return FromEnv()
}

// FromEnv 由旧的环境变量生成目标（GitHub 版的仓库变量 / 私有化部署的 .env）。
func FromEnv() (Set, error) {
	var s Set
	if reg := os.Getenv("REGISTRY"); reg != "" {
		// AK/SK 只有成对出现才使用（只设置了一个时等同于没有配置，与旧版本的行为一致）
		ak, sk := firstEnv("HW_AK", "AK"), firstEnv("HW_SK", "SK")
		if ak == "" || sk == "" {
			ak, sk = "", ""
		}
		t := Target{
			ID: "primary", Registry: reg, Namespace: envOr("NAMESPACE", "mirror"),
			Username: os.Getenv("REGISTRY_USERNAME"), Password: os.Getenv("REGISTRY_PASSWORD"),
			AK: ak, SK: sk,
			Layout: os.Getenv("TARGET_LAYOUT"), Type: os.Getenv("TARGET_TYPE"),
			PlainHTTP: os.Getenv("REGISTRY_PLAIN_HTTP") == "true", Insecure: os.Getenv("REGISTRY_INSECURE") == "true",
			PublicRegistry: os.Getenv("PUBLIC_REGISTRY"), Public: true,
		}
		if t.Type == "" && DetectType(reg) == TypeGeneric && !strings.Contains(hostOnly(reg), ".") {
			t.Name = "自带仓库" // compose 内部服务名，如 registry:5000
		}
		s.Targets = append(s.Targets, t)
	}
	if reg := os.Getenv("EXTRA_REGISTRY"); reg != "" {
		s.Targets = append(s.Targets, Target{
			ID: "extra", Registry: reg, Namespace: os.Getenv("EXTRA_NAMESPACE"),
			Username: os.Getenv("EXTRA_USERNAME"), Password: os.Getenv("EXTRA_PASSWORD"),
			Layout: envOr("EXTRA_LAYOUT", LayoutNested), PlainHTTP: os.Getenv("EXTRA_PLAIN_HTTP") == "true",
			Name: "额外目标",
		})
	}
	return s, s.Prepare()
}

// View 是去掉密码后的目标，用于 API 与日志。
type View struct {
	Target
	HasPassword bool `json:"has_password"`
	HasSK       bool `json:"has_sk"`
}

// Redact 返回去掉密码与 SK 的列表。
func (s Set) Redact() []View {
	out := make([]View, 0, len(s.Targets))
	for _, t := range s.Targets {
		v := View{Target: t, HasPassword: t.Password != "", HasSK: t.SK != ""}
		v.Password, v.SK = "", ""
		out = append(out, v)
	}
	return out
}

func hostOnly(hostport string) string {
	if i := strings.LastIndex(hostport, ":"); i > 0 {
		return hostport[:i]
	}
	return hostport
}

func trimScheme(s string) string {
	return strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(s), "https://"), "http://"), "/")
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func firstEnv(keys ...string) string {
	for _, k := range keys {
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	return ""
}
