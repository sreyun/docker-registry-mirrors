package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/sreyun/docker-registry-mirrors/internal/names"
	"github.com/sreyun/docker-registry-mirrors/internal/registry"
	"github.com/sreyun/docker-registry-mirrors/internal/targets"
	"github.com/sreyun/docker-registry-mirrors/internal/upstream"
)

// Subscription 是定时同步：
//
//	track    跟踪一个镜像仓库的新版本：按规则筛选上游标签，同步最新的 Keep 个；可选删除目标仓库中更旧的标签
//	refresh  定时重新同步固定的条目（如 nginx:latest）：上游摘要变化时才同步
type Subscription struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Mode      string `json:"mode"`               // track | refresh
	Source    string `json:"source,omitempty"`   // track：镜像仓库，如 docker.io/library/nginx
	Match     string `json:"match,omitempty"`    // track：标签规则，逗号分隔，如 1.27.*,1.28.*；默认 *
	Exclude   string `json:"exclude,omitempty"`  // track：排除的标签规则，如 *-alpine,*rc*
	Keep      int    `json:"keep,omitempty"`     // track：同步最新的几个，默认 3
	Prune     bool   `json:"prune,omitempty"`    // track：删除目标仓库中符合规则、但不在最新 Keep 个之内的标签
	Items     string `json:"items,omitempty"`    // refresh：每行一项（镜像、HuggingFace 模型、文件）
	Interval  string `json:"interval"`           // 检查间隔：1h、6h、1d、7d 等
	MultiArch bool   `json:"multi_arch"`         // 镜像同步全部架构
	Disabled  bool   `json:"disabled,omitempty"` //

	LastRun   *time.Time `json:"last_run,omitempty"`
	LastJobs  []int      `json:"last_jobs,omitempty"`
	LastMsg   string     `json:"last_msg,omitempty"`
	LastError string     `json:"last_error,omitempty"`
}

const (
	maxSubs      = 200
	maxKeep      = 50
	minInterval  = time.Hour
	maxInterval  = 90 * 24 * time.Hour
	maxSubsItems = 100
)

// parseInterval 支持 6h、1d、7d 等写法，最短 1 小时（测试时可用 SUBSCRIPTION_MIN_INTERVAL 调低）。
func parseInterval(s string) (time.Duration, error) {
	s = strings.TrimSpace(strings.ToLower(s))
	var d time.Duration
	var err error
	if n, ok := strings.CutSuffix(s, "d"); ok {
		var v int
		v, err = strconv.Atoi(n)
		d = time.Duration(v) * 24 * time.Hour
	} else {
		d, err = time.ParseDuration(s)
	}
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("检查间隔不正确：%q（如 6h、1d、7d）", s)
	}
	min := minInterval
	if os.Getenv("SUBSCRIPTION_MIN_INTERVAL") != "" { // 测试用
		if v, err := time.ParseDuration(os.Getenv("SUBSCRIPTION_MIN_INTERVAL")); err == nil {
			min = v
		}
	}
	if d < min || d > maxInterval {
		return 0, fmt.Errorf("检查间隔应在 %s 到 90 天之间", min)
	}
	return d, nil
}

// Normalize 统一写法。
func (s *Subscription) Normalize() {
	s.Name, s.Mode, s.Interval = strings.TrimSpace(s.Name), strings.TrimSpace(s.Mode), strings.TrimSpace(s.Interval)
	s.Match, s.Exclude = normGlobs(s.Match), normGlobs(s.Exclude)
	if s.Mode == "track" {
		if ref, err := names.Image(strings.TrimSpace(s.Source)); err == nil {
			s.Source, _ = names.SplitRef(ref)
		}
		if s.Match == "" {
			s.Match = "*"
		}
		if s.Keep == 0 {
			s.Keep = 3
		}
		s.Items = ""
	} else {
		s.Source, s.Match, s.Exclude, s.Keep, s.Prune = "", "", "", 0, false
		s.Items = strings.TrimSpace(s.Items)
	}
	if s.Interval == "" {
		s.Interval = "1d"
	}
	if s.Name == "" {
		s.Name = s.Source
		if s.Mode == "refresh" {
			s.Name = clip(strings.SplitN(s.Items, "\n", 2)[0], 60)
		}
	}
}

func normGlobs(s string) string {
	var out []string
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || unicode.IsSpace(r) }) {
		out = append(out, f)
	}
	return strings.Join(out, ",")
}

var tagGlobRE = ruleRE // 标签规则与同步策略规则使用同样的字符集

// Validate 校验订阅。
func (s *Subscription) Validate() error {
	if _, err := parseInterval(s.Interval); err != nil {
		return err
	}
	if len(s.Name) > 100 {
		return errors.New("名称太长")
	}
	switch s.Mode {
	case "track":
		if s.Source == "" || !targets.ValidPath(s.Source) || strings.HasPrefix(s.Source, names.OllamaHost+"/") {
			return fmt.Errorf("镜像仓库不正确：%q（如 docker.io/library/nginx；Ollama 模型不支持跟踪版本）", s.Source)
		}
		for _, g := range strings.Split(s.Match+","+s.Exclude, ",") {
			if g != "" && !tagGlobRE.MatchString(g) {
				return fmt.Errorf("标签规则不正确：%q", g)
			}
		}
		if s.Keep < 1 || s.Keep > maxKeep {
			return fmt.Errorf("保留数量应在 1 到 %d 之间", maxKeep)
		}
	case "refresh":
		groups, order, skipped := splitInput(s.Items)
		if len(skipped) > 0 {
			return errors.New(strings.Join(skipped, "；"))
		}
		n := 0
		for _, k := range order {
			n += len(groups[k])
		}
		if n == 0 || n > maxSubsItems {
			return fmt.Errorf("定时同步的条目应为 1 到 %d 项", maxSubsItems)
		}
	default:
		return fmt.Errorf("订阅方式不正确：%q", s.Mode)
	}
	return nil
}

// due 判断是否到了检查时间。
func (s *Subscription) due(now time.Time) bool {
	if s.Disabled {
		return false
	}
	if s.LastRun == nil {
		return true
	}
	d, err := parseInterval(s.Interval)
	return err == nil && !now.Before(s.LastRun.Add(d))
}

// subsStore 保存订阅（<DATA_DIR>/subscriptions.json）。
type subsStore struct {
	path string
	mu   sync.Mutex
	subs []Subscription
}

func openSubs(path string) (*subsStore, error) {
	st := &subsStore{path: path}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &st.subs); err != nil {
		return nil, fmt.Errorf("读取订阅 %s 失败：%w", path, err)
	}
	return st, nil
}

func (st *subsStore) List() []Subscription {
	if st == nil {
		return nil
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	out := make([]Subscription, len(st.subs))
	for i, s := range st.subs {
		out[i] = s
		out[i].LastJobs = append([]int(nil), s.LastJobs...)
	}
	return out
}

func (st *subsStore) Get(id string) (Subscription, bool) {
	for _, s := range st.List() {
		if s.ID == id {
			return s, true
		}
	}
	return Subscription{}, false
}

// Save 新增或修改（保留运行状态）。
func (st *subsStore) Save(sub Subscription) (Subscription, error) {
	sub.Normalize()
	if err := sub.Validate(); err != nil {
		return Subscription{}, err
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	next := append([]Subscription(nil), st.subs...)
	found := false
	for i := range next {
		if next[i].ID == sub.ID && sub.ID != "" {
			sub.LastRun, sub.LastJobs, sub.LastMsg, sub.LastError = next[i].LastRun, next[i].LastJobs, next[i].LastMsg, next[i].LastError
			next[i] = sub
			found = true
		}
	}
	if !found {
		if len(next) >= maxSubs {
			return Subscription{}, fmt.Errorf("订阅最多 %d 个", maxSubs)
		}
		sub.ID = randomID()
		sub.LastRun, sub.LastJobs, sub.LastMsg, sub.LastError = nil, nil, "", ""
		next = append(next, sub)
	}
	if err := writeJSONFile(st.path, next); err != nil {
		return Subscription{}, err
	}
	st.subs = next
	return sub, nil
}

func (st *subsStore) Delete(id string) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	for i := range st.subs {
		if st.subs[i].ID == id {
			next := append(append([]Subscription(nil), st.subs[:i]...), st.subs[i+1:]...)
			if writeJSONFile(st.path, next) != nil {
				return false
			}
			st.subs = next
			return true
		}
	}
	return false
}

// setStatus 记录一次检查的结果。
func (st *subsStore) setStatus(id string, at time.Time, jobs []int, msg, errMsg string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	for i := range st.subs {
		if st.subs[i].ID == id {
			st.subs[i].LastRun, st.subs[i].LastJobs, st.subs[i].LastMsg, st.subs[i].LastError = &at, jobs, clip(msg, 2000), clip(errMsg, 500)
		}
	}
	_ = writeJSONFile(st.path, st.subs)
}

// ---- 调度 ----

type subRunner struct {
	s       *Server
	mu      sync.Mutex
	running map[string]bool
}

// loop 每分钟检查一次到期的订阅。
func (sr *subRunner) loop(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		sr.tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (sr *subRunner) tick(ctx context.Context) {
	now := time.Now()
	for _, sub := range sr.s.subs.List() {
		if sub.due(now) {
			sr.start(ctx, sub.ID)
		}
	}
}

// start 在后台检查一个订阅；同一订阅同时只运行一次。
func (sr *subRunner) start(ctx context.Context, id string) bool {
	sr.mu.Lock()
	if sr.running[id] {
		sr.mu.Unlock()
		return false
	}
	sr.running[id] = true
	sr.mu.Unlock()
	go func() {
		defer func() {
			sr.mu.Lock()
			delete(sr.running, id)
			sr.mu.Unlock()
		}()
		sub, ok := sr.s.subs.Get(id)
		if !ok {
			return
		}
		rctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
		defer cancel()
		jobs, msg, err := sr.s.runSubscription(rctx, sub)
		errMsg := ""
		if err != nil {
			errMsg = err.Error()
			log.Printf("订阅「%s」检查失败：%v", sub.Name, err)
		}
		sr.s.subs.setStatus(id, time.Now().UTC(), jobs, msg, errMsg)
		sr.s.metrics.subRun(id, err == nil)
		if err != nil || len(jobs) > 0 {
			m := message{Event: EventSubscription, Sub: sub.Name, URL: sr.s.baseOrigin() + "/#/subs"}
			if err != nil {
				m.Title = fmt.Sprintf("⚠️ 订阅「%s」检查失败", sub.Name)
				m.Lines = []string{errMsg}
			} else {
				m.Title = fmt.Sprintf("🔔 订阅「%s」有更新，已开始同步", sub.Name)
				m.Lines = strings.Split(msg, "\n")
			}
			sr.s.notifier.emit(m)
		}
	}()
	return true
}

// runSubscription 检查一个订阅：返回创建的任务、说明与错误。
func (s *Server) runSubscription(ctx context.Context, sub Subscription) ([]int, string, error) {
	primary, ok := s.targets.Get().Primary()
	if !ok {
		return nil, "", errors.New("还没有配置目标仓库")
	}
	var want []string // 需要同步的条目
	var notes []string
	switch sub.Mode {
	case "track":
		keep, tags, pruneList, err := s.trackTags(ctx, sub, primary)
		if err != nil {
			return nil, "", err
		}
		for _, t := range tags {
			want = append(want, sub.Source+":"+t)
		}
		if sub.Prune && len(pruneList) > 0 {
			for _, tag := range pruneList {
				for _, t := range s.targets.Get().Enabled() {
					msg, err := deleteTag(ctx, t, s.cfg.Version, sub.Source, tag, keep)
					if err != nil {
						msg = "删除失败：" + clip(err.Error(), 200)
					}
					notes = append(notes, fmt.Sprintf("清理 %s:%s（%s）：%s", sub.Source, tag, t.Name, msg))
				}
			}
			s.catalog.Invalidate()
		}
	case "refresh":
		var err error
		want, err = s.refreshItems(ctx, sub, primary)
		if err != nil {
			return nil, "", err
		}
	}
	if len(want) == 0 {
		notes = append([]string{"没有变化"}, notes...)
		return nil, strings.Join(notes, "\n"), nil
	}
	groups, order, _ := splitInput(strings.Join(want, "\n"))
	created, skipped, err := s.createJobs(groups, order, submitOpts{
		origin: s.baseOrigin(), requester: "订阅：" + sub.Name, multi: sub.MultiArch, admin: true,
	})
	var ids []int
	for _, j := range created {
		ids = append(ids, j.ID)
	}
	lines := append([]string{fmt.Sprintf("同步 %d 项：%s", len(want), strings.Join(want, "、"))}, skipped...)
	lines = append(lines, notes...)
	return ids, strings.Join(lines, "\n"), err
}

// wantedTags 返回上游符合规则的最新 Keep 个标签（新的在前）。
func (s *Server) wantedTags(ctx context.Context, sub Subscription) ([]string, error) {
	host, path, _ := strings.Cut(sub.Source, "/")
	cl := upstream.RegistryClient(upstream.RegistryHost(host))
	all, err := cl.AllTags(ctx, path, 20000)
	if err != nil {
		return nil, fmt.Errorf("读取上游标签失败：%w", err)
	}
	var hits []string
	for _, t := range all {
		if tagMatches(sub, t) {
			hits = append(hits, t)
		}
	}
	sortTags(hits)
	if len(hits) > sub.Keep {
		hits = hits[:sub.Keep]
	}
	return hits, nil
}

func tagMatches(sub Subscription, tag string) bool {
	match := func(list string) bool {
		for _, g := range strings.Split(list, ",") {
			if g != "" && globRE(strings.ToLower(g), ".").MatchString(strings.ToLower(tag)) {
				return true
			}
		}
		return false
	}
	return match(sub.Match) && !match(sub.Exclude)
}

// trackTags 返回上游最新的 Keep 个标签、其中需要同步的（目标仓库没有、或与上游摘要不同），以及目标仓库中应清理的旧标签。
func (s *Server) trackTags(ctx context.Context, sub Subscription, primary targets.Target) (want, todo, prune []string, err error) {
	want, err = s.wantedTags(ctx, sub)
	if err != nil {
		return nil, nil, nil, err
	}
	if len(want) == 0 { // 规则写错时不能把目标仓库里的标签当成旧版本清理掉
		return nil, nil, nil, fmt.Errorf("上游没有符合规则 %s 的标签", sub.Match)
	}
	host, path, _ := strings.Cut(sub.Source, "/")
	up := upstream.RegistryClient(upstream.RegistryHost(host))
	dst := targetClient(primary, s.cfg.Version)
	repo := primary.Namespace + "/" + primary.Repo(sub.Source)
	have := map[string]bool{}
	existing, _ := dst.AllTags(ctx, repo, 20000) // 仓库还不存在时为空
	for _, t := range existing {
		have[t] = true
	}
	for _, t := range want {
		if !have[t] || changed(ctx, up, path, dst, repo, t, sub.MultiArch) {
			todo = append(todo, t)
		}
	}
	keep := map[string]bool{}
	for _, t := range want {
		keep[t] = true
	}
	for _, t := range existing {
		if !keep[t] && tagMatches(sub, t) {
			prune = append(prune, t)
		}
	}
	sort.Strings(prune)
	return want, todo, prune, nil
}

// changed 比较上游与目标仓库的摘要；无法确定时按没有变化处理（下次再检查）。
// 只同步 linux/amd64 时，目标仓库里是单架构清单，与上游多架构索引中 linux/amd64 的摘要比较。
func changed(ctx context.Context, up *registry.Client, upRepo string, dst *registry.Client, dstRepo, tag string, multi bool) bool {
	d2, err := dst.Digest(ctx, dstRepo, tag)
	if err != nil {
		return true
	}
	d1, err := upstreamDigest(ctx, up, upRepo, tag, multi)
	if err != nil {
		return false
	}
	return d1 != d2
}

func upstreamDigest(ctx context.Context, cl *registry.Client, repo, tag string, multi bool) (string, error) {
	d, err := cl.Digest(ctx, repo, tag)
	if err != nil || multi {
		return d, err
	}
	raw, _, err := cl.FetchManifest(repo, tag)
	if err != nil {
		return d, nil
	}
	var idx struct {
		Manifests []struct {
			Digest   string `json:"digest"`
			Platform *struct {
				OS           string `json:"os"`
				Architecture string `json:"architecture"`
			} `json:"platform"`
		} `json:"manifests"`
	}
	if json.Unmarshal(raw, &idx) == nil {
		for _, m := range idx.Manifests {
			if m.Platform != nil && m.Platform.OS == "linux" && m.Platform.Architecture == "amd64" {
				return m.Digest, nil
			}
		}
	}
	return d, nil
}

// refreshItems 返回需要重新同步的条目：镜像比较摘要，文件只在目标仓库没有时同步，HuggingFace 模型每次都交给同步脚本判断。
func (s *Server) refreshItems(ctx context.Context, sub Subscription, primary targets.Target) ([]string, error) {
	groups, order, _ := splitInput(sub.Items)
	dst := targetClient(primary, s.cfg.Version)
	var out []string
	for _, kind := range order {
		for _, item := range groups[kind] {
			switch kind {
			case "image":
				repoRef, tag := names.SplitRef(item)
				host, path, _ := strings.Cut(repoRef, "/")
				up := upstream.RegistryClient(upstream.RegistryHost(host))
				if changed(ctx, up, path, dst, primary.Namespace+"/"+primary.Repo(repoRef), tag, sub.MultiArch) {
					out = append(out, item)
				}
			case "file":
				_, repo, tag, _, err := names.File(item)
				if err != nil || dst.Exists(ctx, primary.Namespace+"/"+primary.Repo(repo), tag) != nil {
					out = append(out, item)
				}
			default:
				out = append(out, item)
			}
		}
	}
	return out, nil
}

// sortTags 按版本号从新到旧排序：以数字开头的（含 v1.2）视为版本号，排在其他标签（latest 等）之前。
func sortTags(tags []string) {
	sort.SliceStable(tags, func(i, j int) bool {
		vi, vj := isVersion(tags[i]), isVersion(tags[j])
		if vi != vj {
			return vi
		}
		if !vi {
			return tags[i] < tags[j]
		}
		return versionLess(tags[j], tags[i])
	})
}

func isVersion(t string) bool {
	t = strings.TrimPrefix(strings.TrimPrefix(t, "v"), "V")
	return t != "" && t[0] >= '0' && t[0] <= '9'
}

// versionLess 自然排序：数字段按数值比较；一个是另一个的前缀时，多出的部分以 - 开头视为预发布（更旧），否则视为更新。
func versionLess(a, b string) bool {
	ca, cb := chunks(strings.TrimLeft(a, "vV")), chunks(strings.TrimLeft(b, "vV"))
	for i := 0; i < len(ca) && i < len(cb); i++ {
		x, y := ca[i], cb[i]
		nx, ex := strconv.ParseUint(x, 10, 64)
		ny, ey := strconv.ParseUint(y, 10, 64)
		switch {
		case ex == nil && ey == nil:
			if nx != ny {
				return nx < ny
			}
		case ex == nil: // 数字比非数字新：1.2.3 > 1.2.rc
			return false
		case ey == nil:
			return true
		default:
			if x != y {
				return x < y
			}
		}
	}
	if len(ca) == len(cb) {
		return a < b
	}
	if len(ca) < len(cb) { // b 更长
		return !strings.HasPrefix(cb[len(ca)], "-")
	}
	return strings.HasPrefix(ca[len(cb)], "-")
}

// chunks 把 1.27.3-alpine 切成 [1 . 27 . 3 -alpine]：数字段、分隔符段与以 - 开头的后缀。
func chunks(s string) []string {
	var out []string
	for i := 0; i < len(s); {
		j := i + 1
		digit := s[i] >= '0' && s[i] <= '9'
		for j < len(s) && (s[j] >= '0' && s[j] <= '9') == digit && (digit || (s[j] != '.' && s[j] != '-' && s[j] != '_')) {
			j++
		}
		out = append(out, s[i:j])
		i = j
	}
	return out
}

// ---- API ----

func (s *Server) handleListSubs(w http.ResponseWriter, r *http.Request) {
	subs := s.subs.List()
	if subs == nil {
		subs = []Subscription{}
	}
	writeJSON(w, map[string]any{"subscriptions": subs})
}

func (s *Server) handleSaveSub(w http.ResponseWriter, r *http.Request) {
	var sub Subscription
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&sub); err != nil {
		writeErr(w, http.StatusBadRequest, "请求格式不正确")
		return
	}
	if id := r.PathValue("id"); id != "" {
		if _, ok := s.subs.Get(id); !ok {
			writeErr(w, http.StatusNotFound, "订阅不存在")
			return
		}
		sub.ID = id
	} else {
		sub.ID = ""
	}
	saved, err := s.subs.Save(sub)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, saved)
}

func (s *Server) handleDeleteSub(w http.ResponseWriter, r *http.Request) {
	if !s.subs.Delete(r.PathValue("id")) {
		writeErr(w, http.StatusNotFound, "订阅不存在")
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

// handleRunSub 立即检查一次（后台运行，结果显示在订阅列表中）。
func (s *Server) handleRunSub(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := s.subs.Get(id); !ok {
		writeErr(w, http.StatusNotFound, "订阅不存在")
		return
	}
	if !s.subRunner.start(s.ctx, id) {
		writeErr(w, http.StatusConflict, "正在检查中")
		return
	}
	writeJSON(w, map[string]any{"ok": true}, http.StatusAccepted)
}

// handlePreviewSub 预览：按规则列出上游标签中会被同步的（不创建任务）。
func (s *Server) handlePreviewSub(w http.ResponseWriter, r *http.Request) {
	var sub Subscription
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&sub); err != nil {
		writeErr(w, http.StatusBadRequest, "请求格式不正确")
		return
	}
	sub.Normalize()
	if err := sub.Validate(); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if sub.Mode != "track" {
		writeErr(w, http.StatusBadRequest, "只有跟踪新版本的订阅可以预览")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	tags, err := s.wantedTags(ctx, sub)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, map[string]any{"source": sub.Source, "tags": tags})
}
