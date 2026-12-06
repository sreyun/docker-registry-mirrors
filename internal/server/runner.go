package server

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/sreyun/docker-registry-mirrors/internal/targets"
)

// 各类任务对应的同步脚本与环境变量（与 GitHub 工作流相同的约定）
type kindSpec struct {
	script   string // 同步脚本
	inputVar string // prepare 读取的原始输入
	outKey   string // prepare 输出的已校验列表（GITHUB_OUTPUT 中的键）
	listVar  string // sync 读取的列表
	label    string
}

var kinds = map[string]kindSpec{
	"image": {"sync-image.sh", "INPUT_IMAGES", "images", "IMAGES", "镜像"},
	"file":  {"sync-file.sh", "INPUT_URLS", "urls", "URLS", "文件"},
	"hf":    {"sync-hf.sh", "INPUT_MODELS", "models", "MODELS", "HuggingFace 模型"},
}

// Runner 按顺序执行排队的任务（WORKERS 个并发）。
type Runner struct {
	cfg      *Config
	store    *Store
	targets  *targetStore
	settings *settingsStore // 同步策略的大小上限、漏洞扫描等（可为 nil）
	queue    chan int

	authDir string // DOCKER_CONFIG：skopeo / oras 登录各目标仓库的凭据
	regConf string // containers registries.conf：内网仓库允许 HTTP、Docker Hub 镜像源

	mu       sync.Mutex
	cancels  map[int]context.CancelFunc
	canceled map[int]bool
	prepMu   sync.Mutex      // 准备目标仓库（写凭据、registries.conf）时互斥
	harborOK map[string]bool // 已确认存在的 Harbor 项目
	OnDone   func(Job)
}

func NewRunner(cfg *Config, store *Store, ts *targetStore) (*Runner, error) {
	r := &Runner{
		cfg:      cfg,
		store:    store,
		targets:  ts,
		queue:    make(chan int, 4096),
		authDir:  filepath.Join(cfg.DataDir, "auth"),
		regConf:  filepath.Join(cfg.DataDir, "config", "containers", "registries.conf"),
		cancels:  map[int]context.CancelFunc{},
		canceled: map[int]bool{},
		harborOK: map[string]bool{},
	}
	// 启动时没有任务在运行：清掉上次异常退出留下的临时文件与配置快照
	for _, d := range []string{filepath.Join(cfg.DataDir, "tmp"), filepath.Join(cfg.DataDir, "run")} {
		_ = os.RemoveAll(d)
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, err
		}
	}
	if err := os.MkdirAll(r.authDir, 0o700); err != nil {
		return nil, err
	}
	if err := r.writeRegistriesConf(ts.Get()); err != nil {
		return nil, err
	}
	return r, nil
}

// Start 启动 worker，并把服务重启前未完成的任务重新排队。
func (r *Runner) Start(ctx context.Context) {
	for i := 0; i < r.cfg.Workers; i++ {
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case id := <-r.queue:
					r.run(ctx, id)
				}
			}
		}()
	}
	for _, id := range r.store.Pending() {
		_, _ = r.store.Update(id, func(j *Job) { j.Status = StatusQueued; j.Started = nil })
		r.appendLog(id, "== 服务重启，任务重新排队 ==\n")
		r.queue <- id
	}
}

// Enqueue 把新建的任务放入队列。
func (r *Runner) Enqueue(id int) error {
	select {
	case r.queue <- id:
		return nil
	default:
		_, _ = r.store.Update(id, func(j *Job) { j.Status = StatusFailed })
		return errors.New("排队的任务太多，请稍后再试")
	}
}

// Cancel 取消排队中或运行中的任务。
func (r *Runner) Cancel(id int) error {
	j, ok := r.store.Get(id)
	if !ok {
		return errors.New("任务不存在")
	}
	if j.Status == StatusQueued || j.Status == StatusPending {
		// 检查与修改在同一把锁内完成：worker 可能恰好在此时开始执行这个任务
		now := time.Now().UTC()
		done, err := r.store.UpdateIf(id, func(j *Job) bool { return j.Status == StatusQueued || j.Status == StatusPending },
			func(j *Job) { j.Status = StatusCanceled; j.Finished = &now })
		if err != nil || done {
			return err
		}
		j, _ = r.store.Get(id) // 已经开始执行
	}
	switch j.Status {
	case StatusRunning:
		r.mu.Lock()
		cancel := r.cancels[id]
		r.canceled[id] = true
		r.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		return nil
	}
	return errors.New("任务已经结束")
}

func (r *Runner) run(ctx context.Context, id int) {
	j, ok := r.store.Get(id)
	if !ok || j.Status != StatusQueued {
		return // 排队期间被取消
	}
	spec, ok := kinds[j.Kind]
	if !ok {
		return
	}
	// 先登记取消函数，再把状态改为运行中：这样一旦状态变成 running，Cancel 一定能找到它
	jctx, cancel := context.WithTimeout(ctx, r.cfg.JobTimeout)
	defer cancel()
	r.mu.Lock()
	r.cancels[id] = cancel
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		delete(r.cancels, id)
		delete(r.canceled, id)
		r.mu.Unlock()
	}()

	dir := r.store.Dir(id)
	now := time.Now().UTC()
	started, _ := r.store.UpdateIf(id, func(j *Job) bool { return j.Status == StatusQueued },
		func(j *Job) { j.Status = StatusRunning; j.Started = &now; j.Finished = nil })
	if !started {
		return // 刚刚被取消
	}
	for _, f := range []string{"output", "report.md", "results.jsonl"} { // 重启后重新执行：清掉上次的输出
		_ = os.Remove(filepath.Join(dir, f))
	}
	// 每个任务单独的临时目录：取消 / 超时会直接结束脚本（来不及清理），由这里统一删除
	tmp := r.jobTmp(id)
	_ = os.RemoveAll(tmp)
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		log.Printf("任务 #%d：%v", id, err)
	}
	defer os.RemoveAll(tmp)

	logf, err := os.OpenFile(filepath.Join(dir, "log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		log.Printf("任务 #%d：%v", id, err)
		return
	}
	defer logf.Close()
	fmt.Fprintf(logf, "== 任务 #%d 开始：%s %s ==\n", id, spec.label, now.Local().Format("2006-01-02 15:04:05"))

	status, items, results := r.execute(jctx, &j, spec, dir, logf)
	r.mu.Lock()
	userCanceled := r.canceled[id]
	r.mu.Unlock()
	switch {
	case userCanceled:
		status = StatusCanceled
		r.note(dir, "任务已取消。")
	case errors.Is(jctx.Err(), context.DeadlineExceeded):
		status = StatusFailed
		r.note(dir, fmt.Sprintf("任务超过 %s 未完成，已终止（可调整 JOB_TIMEOUT_HOURS）。", r.cfg.JobTimeout))
	case ctx.Err() != nil:
		return // 服务正在退出：保持 running，下次启动时重新排队
	}
	end := time.Now().UTC()
	fmt.Fprintf(logf, "== 任务 #%d 结束：%s（耗时 %s）==\n", id, status, end.Sub(now).Round(time.Second))
	final, _ := r.store.Update(id, func(j *Job) {
		j.Status, j.Finished = status, &end
		if items != nil {
			j.Items = items
		}
		j.Results = results
	})
	if r.OnDone != nil && final != nil {
		r.OnDone(*final)
	}
}

// execute 依次运行 prepare（校验、上游检查）、sync 与漏洞扫描，返回最终状态、实际同步的条目与每项的结果。
func (r *Runner) execute(ctx context.Context, j *Job, spec kindSpec, dir string, logw io.Writer) (string, []string, []ItemResult) {
	status, items, primary := r.sync(ctx, j, spec, dir, logw)
	results, err := readResults(filepath.Join(dir, "results.jsonl"))
	if err != nil {
		fmt.Fprintf(logw, "读取结构化结果失败：%v\n", err)
	}
	if sc := r.settings.Get().Scan; sc.Enabled && ctx.Err() == nil && primary != nil {
		r.scanResults(ctx, j, dir, *primary, results, sc, logw)
	}
	return status, items, results
}

// sync 运行同步脚本；返回状态、条目与本次使用的主目标。
func (r *Runner) sync(ctx context.Context, j *Job, spec kindSpec, dir string, logw io.Writer) (string, []string, *targets.Target) {
	script := filepath.Join(r.cfg.ScriptsDir, spec.script)
	// 目标仓库以任务开始时的配置为准：登录、准备 Harbor 项目，并写出本次任务用的配置快照
	set := r.targets.Get()
	primary, ok := set.Primary()
	if !ok {
		r.note(dir, "还没有配置目标仓库：请在网页「目标仓库」页面添加后重新同步。")
		return StatusFailed, nil, nil
	}
	r.prepareTargets(ctx, set, logw)
	// 快照里补上推算出的客户端地址（compose 内部服务名 → 浏览器访问的主机名），结果里给出的拉取地址才可用
	for i := range set.Targets {
		t := &set.Targets[i]
		if t.PublicRegistry != "" {
			continue
		}
		if host, plain := r.cfg.clientRegistry(*t, hostOf(j.Origin)); host != t.Registry {
			t.PublicRegistry = map[bool]string{true: "http://", false: "https://"}[plain] + host
		}
	}
	snap := filepath.Join(r.cfg.DataDir, "run", fmt.Sprintf("targets-%d.json", j.ID))
	if err := set.Save(snap); err != nil {
		r.note(dir, "写入目标仓库配置失败："+err.Error())
		return StatusFailed, nil, nil
	}
	defer os.Remove(snap)
	env := r.env(j, dir, primary, snap)
	if err := r.script(ctx, script, "prepare", append(env, spec.inputVar+"="+j.Input), dir, logw); err != nil {
		r.note(dir, "校验阶段出错："+err.Error()+"，详见运行日志。")
		return StatusFailed, nil, nil
	}
	out, err := parseOutputs(filepath.Join(dir, "output"))
	if err != nil {
		r.note(dir, "读取校验结果失败："+err.Error())
		return StatusFailed, nil, nil
	}
	if out["allowed"] != "true" { // 输入无效或上游不存在：原因已写进结果
		return StatusFailed, []string{}, nil
	}
	list := out[spec.outKey]
	items := strings.Split(strings.TrimSpace(list), "\n")
	if err := r.script(ctx, script, "sync", append(env, spec.listVar+"="+list), dir, logw); err != nil {
		r.note(dir, "")
		return StatusFailed, items, &primary
	}
	return StatusSucceeded, items, &primary
}

// note 结果为空时（脚本异常退出）补一句说明，保证任务页面有内容可看。
func (r *Runner) note(dir, msg string) {
	p := filepath.Join(dir, "report.md")
	if st, err := os.Stat(p); err == nil && st.Size() > 0 && msg == "" {
		return
	}
	if msg == "" {
		msg = "同步失败，详见运行日志。"
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s\n\n", msg)
}

func (r *Runner) appendLog(id int, s string) {
	f, err := os.OpenFile(filepath.Join(r.store.Dir(id), "log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.WriteString(s)
}

func (r *Runner) script(ctx context.Context, script, arg string, env []string, dir string, logw io.Writer) error {
	cmd := exec.CommandContext(ctx, "bash", script, arg)
	cmd.Dir = dir
	cmd.Env = env
	cmd.Stdout, cmd.Stderr = logw, logw
	setProcGroup(cmd) // 取消时连同 skopeo / oras / curl 子进程一起结束
	cmd.WaitDelay = 15 * time.Second
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	return nil
}

// 不传给同步脚本的环境变量：令牌与登录凭据（脚本通过 DOCKER_CONFIG 中的凭据文件登录）
var hiddenEnv = map[string]bool{"ADMIN_TOKEN": true, "SUBMIT_TOKEN": true, "REGISTRY_USERNAME": true, "REGISTRY_PASSWORD": true}

// env 组装同步脚本的环境变量：沿用 GitHub 工作流的变量名，脚本无需区分运行环境。
func (r *Runner) env(j *Job, dir string, primary targets.Target, snap string) []string {
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		ku := strings.ToUpper(k)
		if hiddenEnv[ku] || ku == "NO_PROXY" || strings.HasPrefix(ku, "GITHUB_") || strings.HasPrefix(ku, "INPUT_") || targetEnv(ku) {
			continue
		}
		env = append(env, kv)
	}
	// 代理：curl 只认小写的 http_proxy，统一补齐两种写法；目标仓库与本机不走代理
	for _, k := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY"} {
		if v := os.Getenv(k); v != "" && os.Getenv(strings.ToLower(k)) == "" {
			env = append(env, strings.ToLower(k)+"="+v)
		}
	}
	// 内网目标仓库不走代理
	noProxy := joinList(os.Getenv("NO_PROXY"), os.Getenv("no_proxy"), r.targetHosts(), "localhost", "127.0.0.1")
	pubHost, pubPlain := r.cfg.clientRegistry(primary, hostOf(j.Origin))
	multi := "all"
	if !j.MultiArch {
		multi = "system"
	}
	origin := j.Origin
	env = append(env,
		"NO_PROXY="+noProxy, "no_proxy="+noProxy,
		"GITHUB_EVENT_NAME=local",
		"GITHUB_OUTPUT="+filepath.Join(dir, "output"),
		"GITHUB_STEP_SUMMARY="+filepath.Join(dir, "report.md"),
		"JOB_URL="+fmt.Sprintf("%s/#/jobs/%d", origin, j.ID),
		"TOOLS_URL="+origin+"/tools",
		// 主目标；其他目标由 swr-mirror targets copy 读取配置快照（凭据已写入 DOCKER_CONFIG）
		"REGISTRY="+primary.Registry,
		"NAMESPACE="+primary.Namespace,
		"TARGET_TYPE="+primary.Type,
		"TARGET_LAYOUT="+primary.Layout,
		"REGISTRY_PLAIN_HTTP="+boolStr(primary.PlainHTTP),
		"REGISTRY_INSECURE="+boolStr(primary.Insecure),
		"PUBLIC_REGISTRY="+pubHost,
		"PUBLIC_PLAIN_HTTP="+boolStr(pubPlain),
		"SYNC_TARGETS_FILE="+snap,
		"SYNC_TARGETS_READY=true",
		"DOCKER_CONFIG="+r.authDir,
		"REGISTRY_AUTH_FILE="+filepath.Join(r.authDir, "config.json"),
		"CONTAINERS_REGISTRIES_CONF="+r.regConf,
		// skopeo 的用户级配置 $XDG_CONFIG_HOME/containers/registries.conf 优先于系统配置
		"XDG_CONFIG_HOME="+filepath.Join(r.cfg.DataDir, "config"),
		"TMPDIR="+r.jobTmp(j.ID), // 模型等大文件落在数据卷上，任务结束后整个删除
		"MULTI_ARCH="+multi,
		"RESULTS_FILE="+filepath.Join(dir, "results.jsonl"),
	)
	// 同步策略：单项大小上限（同步脚本在下载 / 复制前检查）；漏洞扫描设置：是否复制签名
	st := r.settings.Get()
	for k, gb := range map[string]float64{"MAX_IMAGE_BYTES": st.Policy.MaxImageGB, "MAX_FILE_BYTES": st.Policy.MaxFileGB, "MAX_HF_BYTES": st.Policy.MaxHFGB} {
		if gb > 0 {
			env = append(env, fmt.Sprintf("%s=%d", k, int64(gb*(1<<30))))
		}
	}
	if st.Scan.Signatures {
		env = append(env, "COPY_SIGNATURES=true")
	}
	if v := os.Getenv("HF_ENDPOINT"); v != "" {
		env = append(env, "HF_ENDPOINT_SYNC="+strings.TrimSuffix(v, "/"))
	}
	return env
}

// parseOutputs 解析 GITHUB_OUTPUT 格式：key=value 或 key<<分隔符 … 分隔符。
func parseOutputs(path string) (map[string]string, error) {
	out := map[string]string{}
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		line := sc.Text()
		if k, delim, ok := strings.Cut(line, "<<"); ok && !strings.Contains(k, "=") {
			var vals []string
			closed := false
			for sc.Scan() {
				if sc.Text() == delim {
					closed = true
					break
				}
				vals = append(vals, sc.Text())
			}
			if !closed {
				return nil, fmt.Errorf("输出 %s 缺少结束标记", k)
			}
			out[k] = strings.Join(vals, "\n")
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok {
			out[k] = v
		}
	}
	return out, sc.Err()
}

func joinList(parts ...string) string {
	seen := map[string]bool{}
	var out []string
	for _, p := range parts {
		for _, s := range strings.Split(p, ",") {
			if s = strings.TrimSpace(s); s != "" && !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		}
	}
	return strings.Join(out, ",")
}

func hostOnly(hostport string) string {
	if i := strings.LastIndex(hostport, ":"); i > 0 && !strings.Contains(hostport[i:], "]") {
		return hostport[:i]
	}
	return hostport
}

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}
