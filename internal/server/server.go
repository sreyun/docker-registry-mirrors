package server

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sreyun/docker-registry-mirrors/internal/names"
)

//go:embed web
var webFS embed.FS

const (
	maxInputItems = 200
	maxBodyBytes  = 64 << 10
)

// Server 提供 Web 页面与 HTTP API。
type Server struct {
	cfg       *Config
	store     *Store
	targets   *targetStore
	settings  *settingsStore
	subs      *subsStore
	runner    *Runner
	catalog   *catalog
	metrics   *metrics
	notifier  *notifier
	subRunner *subRunner
	storage   storageCache
	mux       *http.ServeMux
	ctx       context.Context // 服务的生命周期（订阅检查等后台任务使用）

	originMu   sync.Mutex
	lastOrigin string // 最近一次网页 / 命令行访问的地址：订阅创建的任务用它生成结果里的链接
}

// New 初始化数据目录、管理令牌与任务队列。
func New(cfg *Config) (*Server, error) {
	if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
		return nil, err
	}
	if err := ensureToken(cfg); err != nil {
		return nil, err
	}
	store, err := OpenStore(cfg.jobsDir(), cfg.KeepJobs)
	if err != nil {
		return nil, err
	}
	ts, err := openTargets(cfg.targetsFile())
	if err != nil {
		return nil, err
	}
	settings, err := openSettings(filepath.Join(cfg.DataDir, "settings.json"))
	if err != nil {
		return nil, err
	}
	subs, err := openSubs(filepath.Join(cfg.DataDir, "subscriptions.json"))
	if err != nil {
		return nil, err
	}
	runner, err := NewRunner(cfg, store, ts)
	if err != nil {
		return nil, err
	}
	runner.settings = settings
	m := newMetrics()
	s := &Server{cfg: cfg, store: store, targets: ts, settings: settings, subs: subs, runner: runner,
		catalog: &catalog{cfg: cfg, store: store, targets: ts}, metrics: m, notifier: newNotifier(settings, m),
		mux: http.NewServeMux(), ctx: context.Background()}
	s.subRunner = &subRunner{s: s, running: map[string]bool{}}
	runner.OnDone = s.jobDone
	s.routes()
	return s, nil
}

// jobDone：任务结束后刷新清单、记录指标、发送通知。
func (s *Server) jobDone(j Job) {
	s.catalog.Invalidate()
	s.metrics.jobDone(j)
	switch j.Status {
	case StatusSucceeded:
		s.notifier.emit(jobMessage(EventSucceeded, j))
	case StatusFailed:
		s.notifier.emit(jobMessage(EventFailed, j))
	}
	for _, r := range j.Results {
		if r.Scan != nil && r.Scan.Warn {
			s.notifier.emit(jobMessage(EventVuln, j))
			break
		}
	}
}

// ensureToken：没有配置 ADMIN_TOKEN 时生成一个，保存在数据目录（只提示位置，不打印到日志）。
func ensureToken(cfg *Config) error {
	if cfg.AdminToken != "" {
		return nil
	}
	p := filepath.Join(cfg.DataDir, "admin-token")
	if b, err := os.ReadFile(p); err == nil && len(strings.TrimSpace(string(b))) >= 16 {
		cfg.AdminToken = strings.TrimSpace(string(b))
		return nil
	}
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return err
	}
	cfg.AdminToken = hex.EncodeToString(buf)
	if err := os.WriteFile(p, []byte(cfg.AdminToken+"\n"), 0o600); err != nil {
		return err
	}
	log.Printf("未设置 ADMIN_TOKEN，已生成管理令牌并保存到 %s（查看：docker compose exec server cat %s）", p, p)
	return nil
}

// Handler 返回 HTTP 处理器（测试用）。
func (s *Server) Handler() http.Handler { return s.mux }

// Run 启动任务队列与 HTTP 服务，ctx 结束时优雅退出（运行中的任务下次启动时重新执行）。
func (s *Server) Run(ctx context.Context) error {
	s.ctx = ctx
	s.runner.Start(ctx)
	go s.subRunner.loop(ctx)
	srv := &http.Server{Addr: s.cfg.Listen, Handler: s.mux, ReadHeaderTimeout: 10 * time.Second}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	set := s.targets.Get()
	if p, ok := set.Primary(); ok {
		log.Printf("swr-mirror serve %s 已启动：%s → %s（共 %d 个目标仓库，%d 个并发任务）", s.cfg.Version, s.cfg.Listen, p.Label(), len(set.Enabled()), s.cfg.Workers)
	} else {
		log.Printf("swr-mirror serve %s 已启动：%s；还没有目标仓库，请在网页「目标仓库」页面添加", s.cfg.Version, s.cfg.Listen)
	}
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
		sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return srv.Shutdown(sctx)
	}
}

func (s *Server) routes() {
	m := s.mux
	m.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "ok\n") })
	m.HandleFunc("GET /api/config", s.handleConfig)
	m.HandleFunc("GET /api/jobs", s.read(s.handleListJobs))
	m.HandleFunc("POST /api/jobs", s.write(s.handleCreateJobs))
	m.HandleFunc("GET /api/jobs/{id}", s.read(s.handleGetJob))
	m.HandleFunc("GET /api/jobs/{id}/log", s.read(s.handleLog))
	m.HandleFunc("POST /api/jobs/{id}/retry", s.write(s.handleRetry))
	m.HandleFunc("POST /api/jobs/{id}/cancel", s.write(s.handleCancel))
	m.HandleFunc("POST /api/jobs/{id}/approve", s.admin(s.handleApprove))
	m.HandleFunc("POST /api/jobs/{id}/reject", s.admin(s.handleReject))
	m.HandleFunc("GET /api/jobs/{id}/files/{name}", s.read(s.handleJobFile))
	m.HandleFunc("POST /api/extract", s.read(s.handleExtract))
	m.HandleFunc("GET /api/storage", s.read(s.handleStorage))
	m.HandleFunc("POST /api/catalog/delete", s.admin(s.handleDeleteCatalog))
	m.HandleFunc("GET /api/settings", s.admin(s.handleGetSettings))
	m.HandleFunc("PUT /api/settings", s.admin(s.handlePutSettings))
	m.HandleFunc("POST /api/settings/notify/test", s.admin(s.handleTestNotify))
	m.HandleFunc("POST /api/settings/policy/check", s.admin(s.handleCheckPolicy))
	m.HandleFunc("GET /api/subscriptions", s.read(s.handleListSubs))
	m.HandleFunc("POST /api/subscriptions", s.admin(s.handleSaveSub))
	m.HandleFunc("POST /api/subscriptions/preview", s.admin(s.handlePreviewSub))
	m.HandleFunc("PUT /api/subscriptions/{id}", s.admin(s.handleSaveSub))
	m.HandleFunc("DELETE /api/subscriptions/{id}", s.admin(s.handleDeleteSub))
	m.HandleFunc("POST /api/subscriptions/{id}/run", s.admin(s.handleRunSub))
	m.HandleFunc("GET /metrics", s.read(s.handleMetrics))
	m.HandleFunc("GET /api/index.json", s.read(s.handleIndex))
	m.HandleFunc("GET /api/targets", s.admin(s.handleListTargets))
	m.HandleFunc("POST /api/targets", s.admin(s.handleSaveTarget))
	m.HandleFunc("PUT /api/targets/{id}", s.admin(s.handleSaveTarget))
	m.HandleFunc("DELETE /api/targets/{id}", s.admin(s.handleDeleteTarget))
	m.HandleFunc("POST /api/targets/{id}/test", s.admin(s.handleTestTarget))
	m.HandleFunc("POST /api/targets/test", s.admin(s.handleTestTarget))
	m.HandleFunc("POST /api/targets/order", s.admin(s.handleOrderTargets))
	m.HandleFunc("GET /tools/{name}", s.serveDir(s.cfg.ToolsDir, regexp.MustCompile(`^[a-z0-9-]+\.(sh|ps1)$`), "text/plain; charset=utf-8"))
	m.HandleFunc("GET /dl/{name}", s.serveDir(s.cfg.DownloadsDir, regexp.MustCompile(`^swr-mirror-[a-z0-9-]+(\.exe)?$`), "application/octet-stream"))
	sub, _ := fs.Sub(webFS, "web")
	static := http.FileServer(http.FS(sub))
	m.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		static.ServeHTTP(w, r)
	})
}

// ---- 认证 ----

// 两级令牌：ADMIN_TOKEN 可以做所有操作（包括管理目标仓库）；SUBMIT_TOKEN（可选）只能提交、重试、取消同步，
// 适合发给命令行用户。没有设置 SUBMIT_TOKEN 时，提交同步也需要管理令牌。
func requestToken(r *http.Request) string {
	tok := r.Header.Get("X-Token")
	if v, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		tok = v
	}
	return strings.TrimSpace(tok)
}

func tokenEqual(got, want string) bool {
	return got != "" && want != "" && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

func (s *Server) isAdmin(r *http.Request) bool { return tokenEqual(requestToken(r), s.cfg.AdminToken) }

// role 返回请求的身份：admin（管理令牌）、submitter（提交令牌）或 viewer。
func (s *Server) role(r *http.Request) string {
	switch {
	case s.isAdmin(r):
		return "admin"
	case s.authorized(r):
		return "submitter"
	}
	return "viewer"
}

// authorized：管理令牌或提交令牌。
func (s *Server) authorized(r *http.Request) bool {
	return s.isAdmin(r) || tokenEqual(requestToken(r), s.cfg.SubmitToken)
}

// write：提交、重试、取消同步（管理令牌或提交令牌）。
func (s *Server) write(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.authorized(r) {
			writeErr(w, http.StatusUnauthorized, "需要令牌（提交令牌 SUBMIT_TOKEN 或管理令牌 ADMIN_TOKEN）。命令行设置 SWR_MIRROR_TOKEN，网页在右上角填写")
			return
		}
		h(w, r)
	}
}

// admin：管理目标仓库（只接受管理令牌：配置里有各仓库的密码）。
func (s *Server) admin(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.isAdmin(r) {
			status := http.StatusUnauthorized
			if s.authorized(r) { // 提交令牌：身份有效但权限不足
				status = http.StatusForbidden
			}
			writeErr(w, status, "这个操作需要管理令牌（ADMIN_TOKEN）")
			return
		}
		h(w, r)
	}
}

func (s *Server) read(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.cfg.ReadAuth && !s.authorized(r) {
			writeErr(w, http.StatusUnauthorized, "查看需要令牌（READ_AUTH=true）")
			return
		}
		h(w, r)
	}
}

// ---- 处理器 ----

func (s *Server) handleConfig(w http.ResponseWriter, r *http.Request) {
	var dl []string
	if entries, err := os.ReadDir(s.cfg.DownloadsDir); err == nil {
		for _, e := range entries {
			if !e.IsDir() && strings.HasPrefix(e.Name(), "swr-mirror-") {
				dl = append(dl, e.Name())
			}
		}
	}
	out := map[string]any{
		"version":   s.cfg.Version,
		"read_auth": s.cfg.ReadAuth,
		"origin":    s.origin(r),
		"downloads": dl,
		"targets":   []map[string]any{},
		"admin":     s.isAdmin(r),
		"role":      s.role(r),
		"scanner":   s.runner.scannerVersion(),
	}
	if requestToken(r) != "" && s.role(r) == "viewer" {
		out["token_invalid"] = true
	}
	s.rememberOrigin(r)
	if !s.cfg.ReadAuth || s.authorized(r) { // READ_AUTH 时不向未授权的访问者展示目标仓库列表
		out["targets"] = s.targetSummary(r.Host)
	}
	if p, ok := s.targets.Get().Primary(); ok { // 客户端从主目标拉取
		host, plain := s.cfg.clientRegistry(p, r.Host)
		out["mirror"], out["registry"], out["namespace"] = s.cfg.mirror(p, r.Host), host, p.Namespace
		out["plain_http"], out["layout"] = plain, p.Layout
	}
	writeJSON(w, out)
}

// jobView 是 API 返回的任务：附带页面地址，详情接口另外附带结果（Markdown）。
type jobView struct {
	Job
	URL    string `json:"url"`
	Report string `json:"report,omitempty"`
}

func (s *Server) view(j Job, withReport bool) jobView {
	v := jobView{Job: j, URL: fmt.Sprintf("%s/#/jobs/%d", j.Origin, j.ID)}
	if withReport {
		b, _, _ := s.store.ReadFile(j.ID, "report.md", 0, 1<<20)
		v.Report = string(b)
	}
	return v
}

func (s *Server) handleListJobs(w http.ResponseWriter, r *http.Request) {
	n, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if n <= 0 || n > 500 {
		n = 100
	}
	jobs := s.store.List(n)
	out := make([]jobView, len(jobs))
	for i, j := range jobs {
		out[i] = s.view(j, false)
	}
	writeJSON(w, map[string]any{"jobs": out})
}

type createReq struct {
	Input     string `json:"input"`
	MultiArch *bool  `json:"multi_arch"`
}

// handleCreateJobs 按类别拆分输入（镜像 / HuggingFace / 文件各建一个任务），无效的条目返回原因。
func (s *Server) handleCreateJobs(w http.ResponseWriter, r *http.Request) {
	var req createReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求格式不正确")
		return
	}
	groups, order, skipped := splitInput(req.Input)
	if len(order) == 0 {
		msg := "没有可同步的内容"
		if len(skipped) > 0 {
			msg += "：" + strings.Join(skipped, "；")
		}
		writeErr(w, http.StatusBadRequest, msg)
		return
	}
	multi := req.MultiArch == nil || *req.MultiArch
	s.rememberOrigin(r)
	jobs, denied, err := s.createJobs(groups, order, submitOpts{origin: s.origin(r), requester: clientIP(r), multi: multi, admin: s.isAdmin(r)})
	skipped = append(skipped, denied...)
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	if len(jobs) == 0 {
		writeErr(w, http.StatusForbidden, "没有可同步的内容："+strings.Join(skipped, "；"))
		return
	}
	created := make([]jobView, len(jobs))
	for i, j := range jobs {
		created[i] = s.view(j, false)
	}
	writeJSON(w, map[string]any{"jobs": created, "skipped": skipped}, http.StatusCreated)
}

type submitOpts struct {
	origin, requester string
	multi             bool
	admin             bool // 管理令牌提交（或订阅）：不需要审批
}

// createJobs 按同步策略处理每一项：禁止的跳过并说明原因，需要审批的单独建待审批任务，其余直接排队。
func (s *Server) createJobs(groups map[string][]string, order []string, o submitOpts) (created []Job, skipped []string, err error) {
	pol := s.settings.Get().Policy
	for _, kind := range order {
		var run, wait []string
		for _, t := range groups[kind] {
			act, rule := pol.Decide(t)
			switch {
			case act == actDeny:
				msg := "同步策略不允许"
				if rule != "" {
					msg += "（规则 " + rule + "）"
				}
				skipped = append(skipped, fmt.Sprintf("%s：%s", clip(t, 100), msg))
			case !o.admin && (act == actApprove || pol.ApproveSubmit):
				wait = append(wait, t)
			default:
				run = append(run, t)
			}
		}
		for _, part := range []struct {
			items   []string
			pending bool
		}{{run, false}, {wait, true}} {
			if len(part.items) == 0 {
				continue
			}
			j := &Job{Kind: kind, Input: strings.Join(part.items, "\n"), MultiArch: o.multi, Origin: o.origin, Requester: o.requester}
			if part.pending {
				j.Status = StatusPending
			}
			if err := s.submit(j); err != nil {
				return created, skipped, err
			}
			created = append(created, *j)
		}
	}
	return created, skipped, nil
}

func (s *Server) submit(j *Job) error {
	if err := s.store.Create(j); err != nil {
		return err
	}
	log.Printf("任务 #%d：%s %s（来自 %s）", j.ID, j.Kind, strings.ReplaceAll(j.Input, "\n", ", "), j.Requester)
	if j.Status == StatusPending {
		s.notifier.emit(jobMessage(EventApproval, *j))
		return nil
	}
	return s.runner.Enqueue(j.ID)
}

// handleApprove 批准待审批的任务。
func (s *Server) handleApprove(w http.ResponseWriter, r *http.Request) {
	j, ok := s.jobFromPath(w, r)
	if !ok {
		return
	}
	note := "管理员已于 " + time.Now().Format("2006-01-02 15:04") + " 批准"
	done, err := s.store.UpdateIf(j.ID, func(j *Job) bool { return j.Status == StatusPending },
		func(j *Job) { j.Status = StatusQueued; j.Note = note })
	if err != nil || !done {
		writeErr(w, http.StatusConflict, "任务不在待审批状态")
		return
	}
	if err := s.runner.Enqueue(j.ID); err != nil {
		writeErr(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

// handleReject 拒绝待审批的任务。
func (s *Server) handleReject(w http.ResponseWriter, r *http.Request) {
	j, ok := s.jobFromPath(w, r)
	if !ok {
		return
	}
	now := time.Now().UTC()
	note := "管理员已于 " + now.Local().Format("2006-01-02 15:04") + " 拒绝"
	done, err := s.store.UpdateIf(j.ID, func(j *Job) bool { return j.Status == StatusPending },
		func(j *Job) { j.Status = StatusRejected; j.Finished = &now; j.Note = note })
	if err != nil || !done {
		writeErr(w, http.StatusConflict, "任务不在待审批状态")
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

var jobFileRE = regexp.MustCompile(`^(scan-[0-9]+\.json|sbom-[0-9]+\.cdx\.json)$`)

// handleJobFile 下载任务的扫描报告与 SBOM。
func (s *Server) handleJobFile(w http.ResponseWriter, r *http.Request) {
	j, ok := s.jobFromPath(w, r)
	if !ok {
		return
	}
	name := r.PathValue("name")
	if !jobFileRE.MatchString(name) {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(filepath.Join(s.store.Dir(j.ID), name))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="job-%d-%s"`, j.ID, name))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, name, st.ModTime(), f)
}

// rememberOrigin 记下访问地址（没有设置 PUBLIC_URL 时，订阅创建的任务用它生成链接）。
func (s *Server) rememberOrigin(r *http.Request) {
	o := s.origin(r)
	s.originMu.Lock()
	s.lastOrigin = o
	s.originMu.Unlock()
}

// baseOrigin 返回本服务的对外地址：PUBLIC_URL、最近一次访问的地址或本机监听地址。
func (s *Server) baseOrigin() string {
	if s.cfg.PublicURL != "" {
		return s.cfg.PublicURL
	}
	s.originMu.Lock()
	defer s.originMu.Unlock()
	if s.lastOrigin != "" {
		return s.lastOrigin
	}
	if strings.HasPrefix(s.cfg.Listen, ":") {
		return "http://localhost" + s.cfg.Listen
	}
	return "http://" + s.cfg.Listen
}

// splitInput 与同步脚本一样按空白、逗号、分号分隔，# 之后是注释；按类别分组并规范化。
func splitInput(input string) (groups map[string][]string, order, skipped []string) {
	groups = map[string][]string{}
	seen := map[string]bool{}
	n := 0
	for _, line := range strings.Split(input, "\n") {
		if i := strings.Index(line, "#"); i >= 0 {
			line = line[:i]
		}
		for _, tok := range strings.FieldsFunc(line, func(r rune) bool {
			return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\r'
		}) {
			if n++; n > maxInputItems {
				skipped = append(skipped, fmt.Sprintf("一次最多提交 %d 项，其余已忽略", maxInputItems))
				return groups, order, skipped
			}
			kind, title, err := names.Classify(tok)
			if err != nil {
				skipped = append(skipped, fmt.Sprintf("%s：%v", clip(tok, 100), err))
				continue
			}
			if seen[title] {
				continue
			}
			seen[title] = true
			if _, ok := groups[kind]; !ok {
				order = append(order, kind)
			}
			groups[kind] = append(groups[kind], title)
		}
	}
	return groups, order, skipped
}

func (s *Server) jobFromPath(w http.ResponseWriter, r *http.Request) (Job, bool) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err == nil {
		if j, ok := s.store.Get(id); ok {
			return j, true
		}
	}
	writeErr(w, http.StatusNotFound, "任务不存在")
	return Job{}, false
}

func (s *Server) handleGetJob(w http.ResponseWriter, r *http.Request) {
	if j, ok := s.jobFromPath(w, r); ok {
		writeJSON(w, s.view(j, true))
	}
}

// handleLog 增量读取运行日志：?offset=<上次返回的 offset>
func (s *Server) handleLog(w http.ResponseWriter, r *http.Request) {
	j, ok := s.jobFromPath(w, r)
	if !ok {
		return
	}
	off, _ := strconv.ParseInt(r.URL.Query().Get("offset"), 10, 64)
	b, next, err := s.store.ReadFile(j.ID, "log", off, 512<<10)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	done := !active(j.Status)
	writeJSON(w, map[string]any{"text": string(b), "offset": next, "done": done, "status": j.Status})
}

func (s *Server) handleRetry(w http.ResponseWriter, r *http.Request) {
	old, ok := s.jobFromPath(w, r)
	if !ok {
		return
	}
	if active(old.Status) {
		writeErr(w, http.StatusConflict, "任务还没有结束")
		return
	}
	// 重新同步同样经过同步策略（策略可能已经修改）
	jobs, skipped, err := s.createJobs(map[string][]string{old.Kind: strings.Split(old.Input, "\n")}, []string{old.Kind},
		submitOpts{origin: s.origin(r), requester: clientIP(r), multi: old.MultiArch, admin: s.isAdmin(r)})
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	if len(jobs) == 0 {
		writeErr(w, http.StatusForbidden, strings.Join(skipped, "；"))
		return
	}
	views := make([]jobView, len(jobs))
	for i, j := range jobs {
		views[i] = s.view(j, false)
	}
	writeJSON(w, map[string]any{"jobs": views, "skipped": skipped}, http.StatusCreated)
}

func (s *Server) handleCancel(w http.ResponseWriter, r *http.Request) {
	j, ok := s.jobFromPath(w, r)
	if !ok {
		return
	}
	if err := s.runner.Cancel(j.ID); err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	items, source := s.catalog.Get(r.Context())
	if items == nil {
		items = []IndexItem{}
	}
	out := map[string]any{"images": items, "source": source}
	if p, ok := s.targets.Get().Primary(); ok {
		out["mirror"], out["layout"] = s.cfg.mirror(p, r.Host), p.Layout
	}
	writeJSON(w, out)
}

func (s *Server) serveDir(dir string, allow *regexp.Regexp, ctype string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		if !allow.MatchString(name) {
			http.NotFound(w, r)
			return
		}
		f, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil || st.IsDir() {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", ctype)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		http.ServeContent(w, r, name, st.ModTime(), f)
	}
}

// ---- 工具函数 ----

var hostHeaderRE = regexp.MustCompile(`^(\[[0-9a-fA-F:.]+\]|[A-Za-z0-9.-]+)(:[0-9]{1,5})?$`)

// origin 返回本服务的对外地址：优先 PUBLIC_URL，否则按请求推算（支持反向代理的 X-Forwarded-Proto）。
func (s *Server) origin(r *http.Request) string {
	if s.cfg.PublicURL != "" {
		return s.cfg.PublicURL
	}
	scheme := "http"
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
		scheme = "https"
	}
	host := r.Host
	if !hostHeaderRE.MatchString(host) {
		host = "localhost" + s.cfg.Listen
		if !strings.HasPrefix(s.cfg.Listen, ":") {
			host = s.cfg.Listen
		}
	}
	return scheme + "://" + host
}

func clientIP(r *http.Request) string {
	if h, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return h
	}
	return r.RemoteAddr
}

func clip(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return string(r)
}

func writeJSON(w http.ResponseWriter, v any, status ...int) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if len(status) > 0 {
		w.WriteHeader(status[0])
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
