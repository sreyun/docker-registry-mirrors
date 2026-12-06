package server

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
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
	cfg   *Config
	store *Store
	queue chan int

	authDir string // DOCKER_CONFIG：skopeo / oras 登录目标仓库的凭据
	regConf string // containers registries.conf：内网仓库允许 HTTP、Docker Hub 镜像源

	mu       sync.Mutex
	cancels  map[int]context.CancelFunc
	canceled map[int]bool
	OnDone   func(Job)
}

func NewRunner(cfg *Config, store *Store) (*Runner, error) {
	r := &Runner{
		cfg:      cfg,
		store:    store,
		queue:    make(chan int, 4096),
		authDir:  filepath.Join(cfg.DataDir, "auth"),
		regConf:  filepath.Join(cfg.DataDir, "config", "containers", "registries.conf"),
		cancels:  map[int]context.CancelFunc{},
		canceled: map[int]bool{},
	}
	if err := r.writeAuth(); err != nil {
		return nil, fmt.Errorf("写入仓库凭据失败：%w", err)
	}
	if err := r.writeRegistriesConf(); err != nil {
		return nil, fmt.Errorf("写入 registries.conf 失败：%w", err)
	}
	if err := os.MkdirAll(filepath.Join(cfg.DataDir, "tmp"), 0o755); err != nil {
		return nil, err
	}
	return r, nil
}

// writeAuth 生成 docker 格式的 config.json（skopeo 通过 REGISTRY_AUTH_FILE、oras 通过 DOCKER_CONFIG 读取），
// 每次启动重写，修改 .env 中的凭据后重启即可生效。
func (r *Runner) writeAuth() error {
	if err := os.MkdirAll(r.authDir, 0o700); err != nil {
		return err
	}
	auths := map[string]any{}
	if r.cfg.Username != "" {
		auths[r.cfg.Registry] = map[string]string{"auth": base64.StdEncoding.EncodeToString([]byte(r.cfg.Username + ":" + r.cfg.Password))}
	}
	b, _ := json.MarshalIndent(map[string]any{"auths": auths}, "", "  ")
	return os.WriteFile(filepath.Join(r.authDir, "config.json"), b, 0o600)
}

func (r *Runner) writeRegistriesConf() error {
	if err := os.MkdirAll(filepath.Dir(r.regConf), 0o755); err != nil {
		return err
	}
	var b strings.Builder
	b.WriteString("# 由 swr-mirror serve 生成，每次启动重写\nunqualified-search-registries = [\"docker.io\"]\n")
	if r.cfg.PlainHTTP || r.cfg.Insecure {
		fmt.Fprintf(&b, "\n[[registry]]\nlocation = %q\ninsecure = true\n", r.cfg.Registry)
	}
	if m := strings.TrimSuffix(trimScheme(os.Getenv("DOCKERHUB_MIRROR")), "/"); m != "" {
		if !hostRE.MatchString(strings.SplitN(m, "/", 2)[0]) {
			return fmt.Errorf("DOCKERHUB_MIRROR 不合法：%q", m)
		}
		fmt.Fprintf(&b, "\n[[registry]]\nprefix = \"docker.io\"\nlocation = \"docker.io\"\n\n[[registry.mirror]]\nlocation = %q\n", m)
	}
	return os.WriteFile(r.regConf, []byte(b.String()), 0o644)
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
	switch j.Status {
	case StatusQueued:
		now := time.Now().UTC()
		_, err := r.store.Update(id, func(j *Job) { j.Status = StatusCanceled; j.Finished = &now })
		return err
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
	for _, f := range []string{"output", "report.md"} { // 重启后重新执行：清掉上次的输出
		_ = os.Remove(filepath.Join(dir, f))
	}
	now := time.Now().UTC()
	_, _ = r.store.Update(id, func(j *Job) { j.Status = StatusRunning; j.Started = &now; j.Finished = nil })

	logf, err := os.OpenFile(filepath.Join(dir, "log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		log.Printf("任务 #%d：%v", id, err)
		return
	}
	defer logf.Close()
	fmt.Fprintf(logf, "== 任务 #%d 开始：%s %s ==\n", id, spec.label, now.Local().Format("2006-01-02 15:04:05"))

	status, items := r.execute(jctx, &j, spec, dir, logf)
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
	})
	if r.OnDone != nil && final != nil {
		r.OnDone(*final)
	}
}

// execute 依次运行 prepare（校验、上游检查）与 sync，返回最终状态与实际同步的条目。
func (r *Runner) execute(ctx context.Context, j *Job, spec kindSpec, dir string, logw io.Writer) (string, []string) {
	script := filepath.Join(r.cfg.ScriptsDir, spec.script)
	env := r.env(j, dir)
	if err := r.script(ctx, script, "prepare", append(env, spec.inputVar+"="+j.Input), dir, logw); err != nil {
		r.note(dir, "校验阶段出错："+err.Error()+"，详见运行日志。")
		return StatusFailed, nil
	}
	out, err := parseOutputs(filepath.Join(dir, "output"))
	if err != nil {
		r.note(dir, "读取校验结果失败："+err.Error())
		return StatusFailed, nil
	}
	if out["allowed"] != "true" { // 输入无效或上游不存在：原因已写进结果
		return StatusFailed, []string{}
	}
	list := out[spec.outKey]
	items := strings.Split(strings.TrimSpace(list), "\n")
	if err := r.script(ctx, script, "sync", append(env, spec.listVar+"="+list), dir, logw); err != nil {
		r.note(dir, "")
		return StatusFailed, items
	}
	return StatusSucceeded, items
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
var hiddenEnv = map[string]bool{"ADMIN_TOKEN": true, "REGISTRY_USERNAME": true, "REGISTRY_PASSWORD": true}

// env 组装同步脚本的环境变量：沿用 GitHub 工作流的变量名，脚本无需区分运行环境。
func (r *Runner) env(j *Job, dir string) []string {
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		ku := strings.ToUpper(k)
		if hiddenEnv[ku] || ku == "NO_PROXY" || strings.HasPrefix(ku, "GITHUB_") || strings.HasPrefix(ku, "INPUT_") {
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
	noProxy := joinList(os.Getenv("NO_PROXY"), os.Getenv("no_proxy"), hostOnly(r.cfg.Registry), "localhost", "127.0.0.1")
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
		"REGISTRY="+r.cfg.Registry,
		"NAMESPACE="+r.cfg.Namespace,
		"PUBLIC_REGISTRY="+j.PublicReg,
		"REGISTRY_PLAIN_HTTP="+boolStr(r.cfg.PlainHTTP),
		"PUBLIC_PLAIN_HTTP="+boolStr(r.cfg.PublicPlain),
		"REGISTRY_INSECURE="+boolStr(r.cfg.Insecure),
		"DOCKER_CONFIG="+r.authDir,
		"REGISTRY_AUTH_FILE="+filepath.Join(r.authDir, "config.json"),
		"CONTAINERS_REGISTRIES_CONF="+r.regConf,
		// skopeo 的用户级配置 $XDG_CONFIG_HOME/containers/registries.conf 优先于系统配置
		"XDG_CONFIG_HOME="+filepath.Join(r.cfg.DataDir, "config"),
		"TMPDIR="+filepath.Join(r.cfg.DataDir, "tmp"), // 模型等大文件落在数据卷上
		"MULTI_ARCH="+multi,
	)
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
