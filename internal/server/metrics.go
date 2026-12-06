package server

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

// metrics 是 Prometheus 指标（/metrics，文本格式，无第三方依赖）。计数器从服务启动时开始累计。
type metrics struct {
	mu        sync.Mutex
	finished  map[[2]string]float64 // kind, status → 结束的任务数
	items     map[[2]string]float64 // kind, result(ok|fail) → 条目数
	bytes     map[string]float64    // kind → 同步的字节数
	durSum    map[string]float64    // kind → 耗时合计（秒）
	durCount  map[string]float64
	scans     map[string]float64 // result(ok|error) → 扫描次数
	vulns     map[string]float64 // severity → 扫描发现的漏洞数（累计）
	notifyErr float64
	subRuns   map[[2]string]float64 // subscription id, result(ok|error)
}

func newMetrics() *metrics {
	return &metrics{
		finished: map[[2]string]float64{}, items: map[[2]string]float64{}, bytes: map[string]float64{},
		durSum: map[string]float64{}, durCount: map[string]float64{}, scans: map[string]float64{},
		vulns: map[string]float64{}, subRuns: map[[2]string]float64{},
	}
}

func (m *metrics) jobDone(j Job) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.finished[[2]string{j.Kind, j.Status}]++
	if j.Started != nil && j.Finished != nil {
		m.durSum[j.Kind] += j.Finished.Sub(*j.Started).Seconds()
		m.durCount[j.Kind]++
	}
	for _, r := range j.Results {
		res := "fail"
		if r.OK {
			res = "ok"
			m.bytes[j.Kind] += float64(r.Size)
		}
		m.items[[2]string{j.Kind, res}]++
		if r.Scan != nil {
			if r.Scan.Error != "" {
				m.scans["error"]++
			} else {
				m.scans["ok"]++
				for sev, n := range r.Scan.Counts {
					m.vulns[sev] += float64(n)
				}
			}
		}
	}
}

func (m *metrics) notifyFailed() {
	m.mu.Lock()
	m.notifyErr++
	m.mu.Unlock()
}

func (m *metrics) subRun(id string, ok bool) {
	res := "ok"
	if !ok {
		res = "error"
	}
	m.mu.Lock()
	m.subRuns[[2]string{id, res}]++
	m.mu.Unlock()
}

func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	var b strings.Builder
	head := func(name, typ, help string) { fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s %s\n", name, help, name, typ) }
	head("swr_mirror_build_info", "gauge", "版本信息")
	fmt.Fprintf(&b, "swr_mirror_build_info{version=%q} 1\n", s.cfg.Version)

	// 当前任务（按状态，KEEP_JOBS 范围内）
	byStatus := map[string]int{}
	for _, j := range s.store.List(0) {
		byStatus[j.Status]++
	}
	head("swr_mirror_jobs", "gauge", "当前保存的任务数（按状态）")
	for _, st := range []string{StatusPending, StatusQueued, StatusRunning, StatusSucceeded, StatusFailed, StatusCanceled, StatusRejected} {
		fmt.Fprintf(&b, "swr_mirror_jobs{status=%q} %d\n", st, byStatus[st])
	}
	set := s.targets.Get()
	head("swr_mirror_targets", "gauge", "启用的目标仓库数")
	fmt.Fprintf(&b, "swr_mirror_targets %d\n", len(set.Enabled()))
	subs := s.subs.List()
	head("swr_mirror_subscriptions", "gauge", "启用的订阅数")
	n := 0
	for _, sub := range subs {
		if !sub.Disabled {
			n++
		}
	}
	fmt.Fprintf(&b, "swr_mirror_subscriptions %d\n", n)
	head("swr_mirror_subscription_last_run_timestamp_seconds", "gauge", "订阅最近一次检查的时间")
	for _, sub := range subs {
		if sub.LastRun != nil {
			fmt.Fprintf(&b, "swr_mirror_subscription_last_run_timestamp_seconds{id=%q,name=%q} %d\n", sub.ID, sub.Name, sub.LastRun.Unix())
		}
	}

	m := s.metrics
	m.mu.Lock()
	head("swr_mirror_jobs_finished_total", "counter", "结束的任务数（服务启动以来）")
	writePairs(&b, "swr_mirror_jobs_finished_total", "kind", "status", m.finished)
	head("swr_mirror_items_total", "counter", "同步的条目数")
	writePairs(&b, "swr_mirror_items_total", "kind", "result", m.items)
	head("swr_mirror_synced_bytes_total", "counter", "同步成功的字节数（镜像按单个架构的压缩大小）")
	writeSingle(&b, "swr_mirror_synced_bytes_total", "kind", m.bytes)
	head("swr_mirror_job_duration_seconds", "summary", "任务耗时")
	for _, k := range sortedKeys(m.durCount) {
		fmt.Fprintf(&b, "swr_mirror_job_duration_seconds_sum{kind=%q} %g\n", k, m.durSum[k])
		fmt.Fprintf(&b, "swr_mirror_job_duration_seconds_count{kind=%q} %g\n", k, m.durCount[k])
	}
	head("swr_mirror_scans_total", "counter", "镜像漏洞扫描次数")
	writeSingle(&b, "swr_mirror_scans_total", "result", m.scans)
	head("swr_mirror_vulnerabilities_found_total", "counter", "扫描发现的漏洞数（按级别累计）")
	writeSingle(&b, "swr_mirror_vulnerabilities_found_total", "severity", m.vulns)
	head("swr_mirror_subscription_runs_total", "counter", "订阅检查次数")
	writePairs(&b, "swr_mirror_subscription_runs_total", "id", "result", m.subRuns)
	head("swr_mirror_notify_failures_total", "counter", "发送失败的通知数")
	fmt.Fprintf(&b, "swr_mirror_notify_failures_total %g\n", m.notifyErr)
	m.mu.Unlock()

	head("swr_mirror_scrape_timestamp_seconds", "gauge", "生成指标的时间")
	fmt.Fprintf(&b, "swr_mirror_scrape_timestamp_seconds %d\n", time.Now().Unix())
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	_, _ = w.Write([]byte(b.String()))
}

func writePairs(b *strings.Builder, name, l1, l2 string, m map[[2]string]float64) {
	keys := make([][2]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i][0] != keys[j][0] {
			return keys[i][0] < keys[j][0]
		}
		return keys[i][1] < keys[j][1]
	})
	for _, k := range keys {
		fmt.Fprintf(b, "%s{%s=%q,%s=%q} %g\n", name, l1, k[0], l2, k[1], m[k])
	}
}

func writeSingle(b *strings.Builder, name, label string, m map[string]float64) {
	for _, k := range sortedKeys(m) {
		fmt.Fprintf(b, "%s{%s=%q} %g\n", name, label, k, m[k])
	}
}

func sortedKeys(m map[string]float64) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
