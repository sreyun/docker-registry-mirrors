package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/sreyun/docker-registry-mirrors/internal/targets"
)

// 镜像漏洞扫描：同步完成后用 Trivy 扫描主仓库中的镜像（按摘要），可同时生成 CycloneDX SBOM。
// 漏洞库首次使用时下载到 <DATA_DIR>/trivy（需要能访问 mirror.gcr.io / ghcr.io，或设置 TRIVY_DB_REPOSITORY 等环境变量）。

var trivyBin = "trivy"

var (
	scannerOnce sync.Once
	scannerVer  string
	// 同一时间只运行一个扫描：并发的任务各自下载漏洞库到同一个缓存目录时，一个进程替换数据库文件，
	// 另一个正在读取（mmap）的进程会崩溃（bbolt SIGSEGV）
	scanMu sync.Mutex
)

// errTrivyCrash 表示 Trivy 进程崩溃（panic / fatal error），多半是漏洞库文件损坏。
var errTrivyCrash = errors.New("Trivy 崩溃")

// scannerVersion 返回 Trivy 版本；镜像里没有 Trivy 时为空。
func (r *Runner) scannerVersion() string {
	scannerOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, trivyBin, "--version").Output()
		if err != nil {
			return
		}
		for _, l := range strings.Split(string(out), "\n") {
			if v, ok := strings.CutPrefix(strings.TrimSpace(l), "Version:"); ok {
				scannerVer = strings.TrimSpace(v)
				return
			}
		}
	})
	return scannerVer
}

// scanResults 扫描本次同步成功的镜像，结果写进 results 并追加到任务结果。
func (r *Runner) scanResults(ctx context.Context, j *Job, dir string, primary targets.Target, results []ItemResult, sc ScanSettings, logw io.Writer) {
	var todo []int
	for i, res := range results {
		if res.OK && res.Kind == "image" && res.Ref != "" {
			todo = append(todo, i)
		}
	}
	if len(todo) == 0 {
		return
	}
	if r.scannerVersion() == "" {
		r.note(dir, "> 漏洞扫描已开启，但镜像中没有 Trivy，已跳过。")
		return
	}
	fmt.Fprintf(logw, "== 漏洞扫描（Trivy %s）==\n", r.scannerVersion())
	cache := filepath.Join(r.cfg.DataDir, "trivy")
	_ = os.MkdirAll(cache, 0o700)
	var lines []string
	for n, i := range todo {
		res := &results[i]
		ref := res.Ref
		if res.Digest != "" { // 按摘要扫描，结果与同步的内容严格对应
			ref = repoOfRef(res.Ref) + "@" + res.Digest
		}
		report := fmt.Sprintf("scan-%d.json", n)
		args := []string{"image", "--quiet", "--format", "json", "--scanners", "vuln", "--cache-dir", cache,
			"--timeout", "30m", "--output", filepath.Join(dir, report)}
		if sc.SBOM {
			args = append(args, "--list-all-pkgs")
		}
		if primary.PlainHTTP || primary.Insecure {
			args = append(args, "--insecure")
		}
		args = append(args, ref)
		out := &ScanResult{}
		var err error
		scanMu.Lock()
		for try := 0; try < 2; try++ { // 失败时重试一次（漏洞库下载中断等）
			sctx, cancel := context.WithTimeout(ctx, 40*time.Minute)
			err = r.trivy(sctx, j, logw, args...)
			cancel()
			if err == nil || ctx.Err() != nil || try == 1 {
				break
			}
			if errors.Is(err, errTrivyCrash) { // 漏洞库可能已损坏：删掉后重新下载
				_ = os.RemoveAll(filepath.Join(cache, "db"))
			}
			fmt.Fprintf(logw, "扫描失败，重试：%v\n", err)
		}
		scanMu.Unlock()
		if err == nil {
			out.Counts, err = countVulns(filepath.Join(dir, report))
		}
		if err != nil {
			out.Error = clip(err.Error(), 200)
			_ = os.Remove(filepath.Join(dir, report))
		} else {
			out.Report = report
			for sev, c := range out.Counts {
				if c > 0 && severityRank[sev] >= severityRank[sc.Warn] {
					out.Warn = true
				}
			}
			if sc.SBOM {
				sbom := fmt.Sprintf("sbom-%d.cdx.json", n)
				cctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
				if err := r.trivy(cctx, j, logw, "convert", "--quiet", "--format", "cyclonedx", "--output", filepath.Join(dir, sbom), filepath.Join(dir, report)); err == nil {
					out.SBOM = sbom
				} else {
					fmt.Fprintf(logw, "生成 SBOM 失败：%v\n", err)
				}
				cancel()
			}
		}
		res.Scan = out
		mark := ""
		if out.Warn {
			mark = " ⚠️"
		}
		lines = append(lines, fmt.Sprintf("- `%s`：%s%s", res.Item, out.Summary(), mark))
		if ctx.Err() != nil {
			break
		}
	}
	r.note(dir, "### 漏洞扫描（Trivy）\n"+strings.Join(lines, "\n")+"\n\n完整报告与 SBOM 可在任务页面下载。")
}

// trivy 运行 Trivy：沿用代理与 TRIVY_* 环境变量，用 DOCKER_CONFIG 中的凭据访问目标仓库。
func (r *Runner) trivy(ctx context.Context, j *Job, logw io.Writer, args ...string) error {
	cmd := exec.CommandContext(ctx, trivyBin, args...)
	var env []string
	for _, kv := range os.Environ() {
		k, v, _ := strings.Cut(kv, "=")
		ku := strings.ToUpper(k)
		// .env 里留空的 TRIVY_* 也会以空值出现，Trivy 会把空值当成配置（如空的漏洞库地址）
		if hiddenEnv[ku] || ku == "NO_PROXY" || targetEnv(ku) || (strings.HasPrefix(ku, "TRIVY_") && v == "") {
			continue
		}
		env = append(env, kv)
	}
	noProxy := joinList(os.Getenv("NO_PROXY"), os.Getenv("no_proxy"), r.targetHosts(), "localhost", "127.0.0.1")
	env = append(env, "NO_PROXY="+noProxy, "no_proxy="+noProxy, "DOCKER_CONFIG="+r.authDir, "TMPDIR="+r.jobTmp(j.ID),
		// 下载漏洞库时 HTTP/2 偶尔会让 Trivy 崩溃（Go 的 http2 客户端 panic），改用 HTTP/1.1
		"GODEBUG=http2client=0")
	cmd.Env = env
	stderr := &tailBuffer{n: 4096}
	cmd.Stdout = logw
	cmd.Stderr = io.MultiWriter(logw, stderr)
	setProcGroup(cmd)
	cmd.WaitDelay = 15 * time.Second
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		msg := strings.TrimSpace(stderr.String())
		if i := strings.Index(msg, "fatal error:"); i >= 0 || strings.Contains(msg, "panic:") || strings.Contains(msg, "SIGSEGV") {
			if i < 0 {
				i = 0
			}
			first, _, _ := strings.Cut(msg[i:], "\n")
			return fmt.Errorf("%w：%s", errTrivyCrash, first)
		}
		if i := strings.LastIndex(msg, "\n"); i >= 0 {
			msg = msg[i+1:]
		}
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("%s", msg)
	}
	return nil
}

// countVulns 统计 Trivy JSON 报告中各级别的漏洞数。
func countVulns(path string) (map[string]int, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var rep struct {
		Results []struct {
			Vulnerabilities []struct {
				VulnerabilityID string `json:"VulnerabilityID"`
				PkgName         string `json:"PkgName"`
				Severity        string `json:"Severity"`
			} `json:"Vulnerabilities"`
		} `json:"Results"`
	}
	if err := json.Unmarshal(b, &rep); err != nil {
		return nil, fmt.Errorf("解析扫描报告失败：%w", err)
	}
	counts := map[string]int{}
	seen := map[string]bool{}
	for _, res := range rep.Results {
		for _, v := range res.Vulnerabilities {
			k := v.VulnerabilityID + " " + v.PkgName
			if seen[k] {
				continue
			}
			seen[k] = true
			counts[strings.ToUpper(v.Severity)]++
		}
	}
	return counts, nil
}

// repoOfRef 去掉引用的标签或摘要。
func repoOfRef(ref string) string {
	if i := strings.Index(ref, "@"); i >= 0 {
		return ref[:i]
	}
	if i := strings.LastIndex(ref, ":"); i > strings.LastIndex(ref, "/") {
		return ref[:i]
	}
	return ref
}

// tailBuffer 只保留最后 n 个字节（错误信息在输出末尾）。
type tailBuffer struct {
	b []byte
	n int
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > t.n {
		t.b = t.b[len(t.b)-t.n:]
	}
	return len(p), nil
}

func (t *tailBuffer) String() string { return string(t.b) }
