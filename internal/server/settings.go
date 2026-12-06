package server

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

// Settings 是网页「设置」页面管理的配置（<DATA_DIR>/settings.json，0600：通知地址里有密钥）。
type Settings struct {
	Policy Policy       `json:"policy"`
	Scan   ScanSettings `json:"scan"`
	Notify []Webhook    `json:"notify"`
}

// Policy 是同步策略：先看禁止规则，再看允许规则，都不匹配时按 Default 处理。
type Policy struct {
	Allow         []string `json:"allow"`
	Deny          []string `json:"deny"`
	Default       string   `json:"default"`        // allow（默认）| approve | deny：不匹配任何规则时
	ApproveSubmit bool     `json:"approve_submit"` // 用提交令牌提交的同步都需要管理员审批
	MaxImageGB    float64  `json:"max_image_gb"`   // 单个镜像（单个架构，压缩后）的大小上限；0 表示不限
	MaxFileGB     float64  `json:"max_file_gb"`    // 单个文件；同步脚本本身限制 2 GiB
	MaxHFGB       float64  `json:"max_hf_gb"`      // 单个 HuggingFace 模型；不设置时 40 GiB
}

// ScanSettings 是供应链安全相关的设置。
type ScanSettings struct {
	Enabled    bool   `json:"enabled"`    // 同步后用 Trivy 扫描镜像漏洞
	SBOM       bool   `json:"sbom"`       // 同时生成 CycloneDX 格式的 SBOM
	Warn       string `json:"warn"`       // 达到该级别的漏洞在结果与通知中标出：CRITICAL | HIGH | MEDIUM
	Signatures bool   `json:"signatures"` // 同步镜像时一并复制 cosign 签名、证明与 SBOM（sha256-<摘要>.sig/.att/.sbom 标签）
}

// Webhook 是一个通知渠道。
type Webhook struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Type     string   `json:"type"` // wecom | dingtalk | feishu | webhook
	URL      string   `json:"url,omitempty"`
	Secret   string   `json:"secret,omitempty"` // 钉钉 / 飞书的加签密钥；通用 Webhook 用于 HMAC 签名
	Events   []string `json:"events"`
	Disabled bool     `json:"disabled,omitempty"`
}

// 通知事件
const (
	EventSucceeded    = "succeeded"    // 同步成功
	EventFailed       = "failed"       // 同步失败（含部分失败）
	EventApproval     = "approval"     // 有同步等待审批
	EventVuln         = "vuln"         // 扫描发现达到级别的漏洞
	EventSubscription = "subscription" // 订阅发现新版本、或检查出错
)

var allEvents = map[string]bool{EventSucceeded: true, EventFailed: true, EventApproval: true, EventVuln: true, EventSubscription: true}

var webhookTypes = map[string]string{"wecom": "企业微信", "dingtalk": "钉钉", "feishu": "飞书", "webhook": "通用 Webhook"}

const (
	maxRules    = 500
	maxWebhooks = 20
)

var ruleRE = regexp.MustCompile(`^[A-Za-z0-9._:/@*?-]{1,200}$`)

// Normalize 去掉空规则、统一写法。
func (p *Policy) Normalize() {
	clean := func(in []string) []string {
		var out []string
		seen := map[string]bool{}
		for _, r := range in {
			r = normRule(r)
			if r != "" && !seen[r] {
				seen[r] = true
				out = append(out, r)
			}
		}
		return out
	}
	p.Allow, p.Deny = clean(p.Allow), clean(p.Deny)
	if p.Default == "" {
		p.Default = "allow"
	}
}

func normRule(r string) string {
	r = strings.ToLower(strings.TrimSpace(r))
	r = strings.TrimPrefix(strings.TrimPrefix(r, "https://"), "http://")
	return r
}

// Validate 校验策略。
func (p *Policy) Validate() error {
	switch p.Default {
	case "allow", "approve", "deny":
	default:
		return fmt.Errorf("默认处理方式不正确：%q", p.Default)
	}
	if len(p.Allow)+len(p.Deny) > maxRules {
		return fmt.Errorf("规则最多 %d 条", maxRules)
	}
	for _, r := range append(append([]string{}, p.Allow...), p.Deny...) {
		if !ruleRE.MatchString(r) {
			return fmt.Errorf("规则 %q 不正确：只能包含字母、数字与 . _ : / @ - 以及通配符 * ? ", r)
		}
	}
	for _, v := range []float64{p.MaxImageGB, p.MaxFileGB, p.MaxHFGB} {
		if v < 0 || v > 10000 {
			return errors.New("大小上限应在 0 到 10000 GB 之间")
		}
	}
	return nil
}

// 策略决定
const (
	actAllow   = "allow"
	actApprove = "approve"
	actDeny    = "deny"
)

// Decide 判断一项同步请求（splitInput 规范化后的写法）如何处理，并返回命中的规则。
func (p *Policy) Decide(title string) (action, rule string) {
	subj := policySubject(title)
	for _, r := range p.Deny {
		if matchRule(r, subj) {
			return actDeny, r
		}
	}
	for _, r := range p.Allow {
		if matchRule(r, subj) {
			return actAllow, r
		}
	}
	if p.Default == "" {
		return actAllow, ""
	}
	return p.Default, ""
}

// policySubject：规则匹配的对象。镜像为 docker.io/library/nginx:1.27；HuggingFace 为 huggingface.co/<名称>[@版本]；
// 文件为去掉 https:// 的地址。不区分大小写。
func policySubject(title string) string { return normRule(title) }

// matchRule：* 匹配一级路径内的任意字符（不含 /），** 匹配任意字符，? 匹配一个字符；
// 没有通配符的规则按前缀匹配到路径边界：docker.io/library 匹配 docker.io/library/nginx:1.27，
// docker.io/library/nginx 匹配它的所有标签。
func matchRule(rule, subj string) bool {
	if !strings.ContainsAny(rule, "*?") {
		if subj == rule {
			return true
		}
		if strings.HasPrefix(subj, rule) {
			switch subj[len(rule)] {
			case '/', ':', '@':
				return true
			}
		}
		return false
	}
	return globRE(rule, "[^/]").MatchString(subj)
}

var globCache sync.Map

// globRE 把通配符规则转成正则；one 是 * 与 ? 能匹配的字符类（规则用 [^/]，标签用 .）。
func globRE(glob, one string) *regexp.Regexp {
	key := one + "\x00" + glob
	if re, ok := globCache.Load(key); ok {
		return re.(*regexp.Regexp)
	}
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(glob); i++ {
		switch c := glob[i]; c {
		case '*':
			if i+1 < len(glob) && glob[i+1] == '*' {
				b.WriteString(".*")
				i++
			} else {
				b.WriteString(one + "*")
			}
		case '?':
			b.WriteString(one)
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	b.WriteString("$")
	re := regexp.MustCompile(b.String())
	globCache.Store(key, re)
	return re
}

// Normalize / Validate 扫描设置。
func (s *ScanSettings) Normalize() {
	s.Warn = strings.ToUpper(strings.TrimSpace(s.Warn))
	if s.Warn == "" {
		s.Warn = "CRITICAL"
	}
}

func (s *ScanSettings) Validate() error {
	if severityRank[s.Warn] == 0 {
		return fmt.Errorf("漏洞级别不正确：%q", s.Warn)
	}
	return nil
}

var severityRank = map[string]int{"LOW": 1, "MEDIUM": 2, "HIGH": 3, "CRITICAL": 4}

// Normalize / Validate 通知渠道。
func (w *Webhook) Normalize() {
	w.Name, w.Type, w.URL, w.Secret = strings.TrimSpace(w.Name), strings.TrimSpace(w.Type), strings.TrimSpace(w.URL), strings.TrimSpace(w.Secret)
	if w.Name == "" {
		w.Name = webhookTypes[w.Type]
	}
	var ev []string
	seen := map[string]bool{}
	for _, e := range w.Events {
		if e = strings.TrimSpace(e); e != "" && !seen[e] {
			seen[e] = true
			ev = append(ev, e)
		}
	}
	w.Events = ev
}

func (w *Webhook) Validate() error {
	if webhookTypes[w.Type] == "" {
		return fmt.Errorf("通知类型不正确：%q", w.Type)
	}
	u, err := url.Parse(w.URL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || len(w.URL) > 1000 {
		return fmt.Errorf("通知「%s」的地址不正确", w.Name)
	}
	if len(w.Name) > 100 || len(w.Secret) > 500 {
		return errors.New("名称或密钥太长")
	}
	if len(w.Events) == 0 {
		return fmt.Errorf("通知「%s」至少选择一个事件", w.Name)
	}
	for _, e := range w.Events {
		if !allEvents[e] {
			return fmt.Errorf("未知的事件：%q", e)
		}
	}
	return nil
}

// Wants 判断是否订阅了某个事件。
func (w *Webhook) Wants(ev string) bool {
	if w.Disabled {
		return false
	}
	for _, e := range w.Events {
		if e == ev {
			return true
		}
	}
	return false
}

// settingsStore 保存设置。
type settingsStore struct {
	path string
	mu   sync.Mutex
	s    Settings
}

func defaultSettings() Settings {
	s := Settings{}
	s.Policy.Normalize()
	s.Scan.Normalize()
	return s
}

func openSettings(path string) (*settingsStore, error) {
	st := &settingsStore{path: path, s: defaultSettings()}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return nil, err
	}
	var s Settings
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("读取设置 %s 失败：%w", path, err)
	}
	s.Policy.Normalize()
	s.Scan.Normalize()
	st.s = s
	return st, nil
}

// Get 返回设置的深拷贝。
func (st *settingsStore) Get() Settings {
	if st == nil {
		return defaultSettings()
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.s.clone()
}

func (s Settings) clone() Settings {
	b, _ := json.Marshal(s)
	var c Settings
	_ = json.Unmarshal(b, &c)
	return c
}

// Update 在锁内修改设置，校验通过后保存。
func (st *settingsStore) Update(fn func(*Settings) error) (Settings, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	next := st.s.clone()
	if err := fn(&next); err != nil {
		return Settings{}, err
	}
	next.Policy.Normalize()
	next.Scan.Normalize()
	if err := next.Policy.Validate(); err != nil {
		return Settings{}, err
	}
	if err := next.Scan.Validate(); err != nil {
		return Settings{}, err
	}
	if len(next.Notify) > maxWebhooks {
		return Settings{}, fmt.Errorf("通知渠道最多 %d 个", maxWebhooks)
	}
	ids := map[string]bool{}
	for i := range next.Notify {
		w := &next.Notify[i]
		w.Normalize()
		if err := w.Validate(); err != nil {
			return Settings{}, err
		}
		if w.ID == "" || ids[w.ID] {
			w.ID = randomID()
		}
		ids[w.ID] = true
	}
	if err := writeJSONFile(st.path, next); err != nil {
		return Settings{}, err
	}
	st.s = next
	return next.clone(), nil
}

func randomID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// writeJSONFile 原子写入只有服务用户可读（0600）的 JSON 文件。
func writeJSONFile(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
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

// ---- API ----

// webhookView 不回显地址与密钥：地址里通常带着机器人的令牌。
type webhookView struct {
	Webhook
	URLHint   string `json:"url_hint"`
	HasSecret bool   `json:"has_secret"`
}

func redactWebhooks(ws []Webhook) []webhookView {
	out := make([]webhookView, 0, len(ws))
	for _, w := range ws {
		v := webhookView{Webhook: w, HasSecret: w.Secret != ""}
		if u, err := url.Parse(w.URL); err == nil {
			v.URLHint = u.Scheme + "://" + u.Host + "/…"
		}
		v.URL, v.Secret = "", ""
		out = append(out, v)
	}
	return out
}

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	cur := s.settings.Get()
	writeJSON(w, map[string]any{
		"policy": cur.Policy, "scan": cur.Scan, "notify": redactWebhooks(cur.Notify),
		"scanner": s.runner.scannerVersion(),
	})
}

type settingsReq struct {
	Policy *Policy       `json:"policy"`
	Scan   *ScanSettings `json:"scan"`
	Notify *[]Webhook    `json:"notify"` // 地址、密钥留空表示沿用该 ID 已保存的值
}

func (s *Server) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	var req settingsReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求格式不正确")
		return
	}
	next, err := s.settings.Update(func(cur *Settings) error {
		if req.Policy != nil {
			cur.Policy = *req.Policy
		}
		if req.Scan != nil {
			cur.Scan = *req.Scan
		}
		if req.Notify != nil {
			old := map[string]Webhook{}
			for _, o := range cur.Notify {
				old[o.ID] = o
			}
			ws := *req.Notify
			for i := range ws {
				fillWebhookSecrets(&ws[i], old)
			}
			cur.Notify = ws
		}
		return nil
	})
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, map[string]any{"policy": next.Policy, "scan": next.Scan, "notify": redactWebhooks(next.Notify)})
}

func fillWebhookSecrets(w *Webhook, old map[string]Webhook) {
	o, ok := old[w.ID]
	if !ok {
		return
	}
	if strings.TrimSpace(w.URL) == "" {
		w.URL = o.URL
	}
	if strings.TrimSpace(w.Secret) == "" && w.Type == o.Type {
		w.Secret = o.Secret
	}
}

type policyCheckReq struct {
	Policy *Policy `json:"policy"` // 草稿；为空时用已保存的策略
	Input  string  `json:"input"`
}

// handleCheckPolicy 预览同步策略对一组名字的处理结果（不创建任务）。
func (s *Server) handleCheckPolicy(w http.ResponseWriter, r *http.Request) {
	var req policyCheckReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求格式不正确")
		return
	}
	pol := s.settings.Get().Policy
	if req.Policy != nil {
		pol = *req.Policy
		pol.Normalize()
		if err := pol.Validate(); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	groups, order, skipped := splitInput(req.Input)
	var out []map[string]string
	for _, kind := range order {
		for _, t := range groups[kind] {
			act, rule := pol.Decide(t)
			if act != actDeny && pol.ApproveSubmit && act == actAllow {
				act = "allow_admin" // 管理令牌直接同步，提交令牌需要审批
			}
			out = append(out, map[string]string{"item": t, "kind": kind, "action": act, "rule": rule})
		}
	}
	writeJSON(w, map[string]any{"results": out, "skipped": skipped})
}

// handleTestNotify 发送一条测试消息（表单里的配置；地址、密钥留空时沿用已保存的值）。
func (s *Server) handleTestNotify(w http.ResponseWriter, r *http.Request) {
	var hook Webhook
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&hook); err != nil {
		writeErr(w, http.StatusBadRequest, "请求格式不正确")
		return
	}
	old := map[string]Webhook{}
	for _, o := range s.settings.Get().Notify {
		old[o.ID] = o
	}
	fillWebhookSecrets(&hook, old)
	hook.Normalize()
	if len(hook.Events) == 0 {
		hook.Events = []string{EventSucceeded}
	}
	if err := hook.Validate(); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	msg := message{Event: "test", Title: "swr-mirror 测试消息", Lines: []string{"通知配置正常。"}, URL: s.origin(r)}
	if err := s.notifier.send(r.Context(), hook, msg); err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}
