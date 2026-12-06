package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sreyun/docker-registry-mirrors/internal/registry"
	"github.com/sreyun/docker-registry-mirrors/internal/targets"
	"github.com/sreyun/docker-registry-mirrors/internal/upstream"
)

func TestPolicyDecide(t *testing.T) {
	p := Policy{Allow: []string{"docker.io/library", "ghcr.io/myorg/**", "huggingface.co/qwen/*"}, Deny: []string{"docker.io/library/evil", "*.example.com/**"}, Default: "approve"}
	p.Normalize()
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{
		"docker.io/library/nginx:1.27":       actAllow,
		"docker.io/library/evil:1":           actDeny,
		"docker.io/library/evilx:1":          actAllow, // 前缀匹配只到路径边界
		"ghcr.io/myorg/a/b:v1":               actAllow,
		"ghcr.io/other/a:v1":                 actApprove,
		"huggingface.co/Qwen/Qwen3-0.6B":     actAllow, // 不区分大小写
		"huggingface.co/Qwen/Qwen3-0.6B@dev": actAllow,
		"registry.example.com/x/y:1":         actDeny,
		"https://github.com/jqlang/jq/releases/download/jq-1.8.2/jq-linux-amd64": actApprove,
	}
	for in, want := range cases {
		if got, _ := p.Decide(in); got != want {
			t.Errorf("%s：%s，期望 %s", in, got, want)
		}
	}
	bad := Policy{Allow: []string{"a b"}, Default: "allow"}
	if bad.Validate() == nil {
		t.Fatal("含空格的规则应报错")
	}
}

func TestSortTags(t *testing.T) {
	tags := []string{"latest", "1.9.0", "1.10.0", "1.10.0-rc1", "v1.2", "1.10", "stable", "1.10.1-alpine", "1.10.1"}
	sortTags(tags)
	want := []string{"1.10.1", "1.10.1-alpine", "1.10.0", "1.10.0-rc1", "1.10", "1.9.0", "v1.2", "latest", "stable"}
	if !reflect.DeepEqual(tags, want) {
		t.Fatalf("got %v\nwant %v", tags, want)
	}
	sub := Subscription{Match: "1.*,v*", Exclude: "*-rc*,*-alpine"}
	for tag, want := range map[string]bool{"1.10.0": true, "1.10.0-rc1": false, "1.10.1-alpine": false, "v1.2": true, "latest": false} {
		if tagMatches(sub, tag) != want {
			t.Errorf("tagMatches(%s) != %v", tag, want)
		}
	}
}

const (
	adminTok  = "secret-token-123"
	submitTok = "submit-token-4567890"
)

func newAPIServer(t *testing.T, env map[string]string) *Server {
	t.Helper()
	t.Setenv("ADMIN_TOKEN", adminTok)
	t.Setenv("SUBMIT_TOKEN", submitTok)
	t.Setenv("DATA_DIR", t.TempDir())
	t.Setenv("REGISTRY", "")
	for k, v := range env {
		t.Setenv(k, v)
	}
	cfg, err := LoadConfig("test")
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func doJSON(t *testing.T, s *Server, method, path, body, tok string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func jobAt(out map[string]any, i int) map[string]any { return out["jobs"].([]any)[i].(map[string]any) }

func TestPolicyAndApproval(t *testing.T) {
	s := newAPIServer(t, nil)
	if code, _ := doJSON(t, s, "PUT", "/api/settings", `{"policy":{"allow":["docker.io/library"]}}`, submitTok); code != http.StatusForbidden {
		t.Fatalf("提交令牌不能修改设置：%d", code)
	}
	code, out := doJSON(t, s, "PUT", "/api/settings", `{"policy":{"allow":["docker.io/library"],"deny":["docker.io/evil"],"default":"approve","max_image_gb":2}}`, adminTok)
	if code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	code, out = doJSON(t, s, "POST", "/api/jobs", `{"input":"nginx:1.27 evil/x:1 ghcr.io/a/b:1"}`, submitTok)
	if code != http.StatusCreated {
		t.Fatalf("%d %v", code, out)
	}
	if len(out["jobs"].([]any)) != 2 || len(out["skipped"].([]any)) != 1 || !strings.Contains(out["skipped"].([]any)[0].(string), "同步策略不允许") {
		t.Fatalf("%v", out)
	}
	run, wait := jobAt(out, 0), jobAt(out, 1)
	if run["status"] != StatusQueued || run["input"] != "docker.io/library/nginx:1.27" || wait["status"] != StatusPending || wait["input"] != "ghcr.io/a/b:1" {
		t.Fatalf("%v", out["jobs"])
	}
	id := int(wait["id"].(float64))
	path := "/api/jobs/" + strconv.Itoa(id)
	if code, _ := doJSON(t, s, "POST", path+"/approve", "", submitTok); code != http.StatusForbidden {
		t.Fatal("提交令牌不能审批")
	}
	if code, out := doJSON(t, s, "POST", path+"/approve", "", adminTok); code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	if j, _ := s.store.Get(id); j.Status != StatusQueued || !strings.Contains(j.Note, "批准") {
		t.Fatalf("%+v", j)
	}
	if code, _ := doJSON(t, s, "POST", path+"/approve", "", adminTok); code != http.StatusConflict {
		t.Fatal("重复审批应返回 409")
	}
	// 管理令牌提交不需要审批；全部被禁止时返回 403
	_, out = doJSON(t, s, "POST", "/api/jobs", `{"input":"quay.io/a/b:1"}`, adminTok)
	if jobAt(out, 0)["status"] != StatusQueued {
		t.Fatalf("%v", out)
	}
	if code, _ := doJSON(t, s, "POST", "/api/jobs", `{"input":"evil/x:2"}`, adminTok); code != http.StatusForbidden {
		t.Fatal("全部被禁止时应返回 403")
	}
	// 拒绝；待审批的任务不会被清理，也可以由提交者取消
	_, out = doJSON(t, s, "POST", "/api/jobs", `{"input":"quay.io/c/d:1"}`, submitTok)
	id = int(jobAt(out, 0)["id"].(float64))
	if code, _ := doJSON(t, s, "POST", "/api/jobs/"+strconv.Itoa(id)+"/reject", "", adminTok); code != 200 {
		t.Fatal("拒绝失败")
	}
	if j, _ := s.store.Get(id); j.Status != StatusRejected || j.Finished == nil {
		t.Fatalf("%+v", j)
	}
	_, out = doJSON(t, s, "POST", "/api/jobs", `{"input":"quay.io/e/f:1"}`, submitTok)
	id = int(jobAt(out, 0)["id"].(float64))
	if code, _ := doJSON(t, s, "POST", "/api/jobs/"+strconv.Itoa(id)+"/cancel", "", submitTok); code != 200 {
		t.Fatal("待审批的任务应可以取消")
	}
	// 大小上限传给同步脚本
	env := s.runner.env(&Job{ID: 1, Origin: "http://x"}, t.TempDir(), targets.Target{}, "")
	if !slices.Contains(env, "MAX_IMAGE_BYTES=2147483648") || slices.ContainsFunc(env, func(kv string) bool { return strings.HasPrefix(kv, "MAX_FILE_BYTES=") }) {
		t.Fatalf("大小上限环境变量不正确")
	}
	// 重新同步同样经过策略
	code, out = doJSON(t, s, "POST", "/api/jobs/"+strconv.Itoa(int(run["id"].(float64)))+"/retry", "", submitTok)
	if code != http.StatusConflict { // 还在排队
		t.Fatalf("%d %v", code, out)
	}
}

func TestSettingsSecretsAndNotify(t *testing.T) {
	var mu sync.Mutex
	var got []*http.Request
	var bodies []string
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		got, bodies = append(got, r), append(bodies, string(b))
		mu.Unlock()
		if strings.Contains(r.URL.Path, "bad") {
			w.Write([]byte(`{"errcode":310000,"errmsg":"sign not match"}`))
			return
		}
		w.Write([]byte(`{"errcode":0,"code":0}`))
	}))
	defer hook.Close()
	s := newAPIServer(t, nil)
	body := `{"notify":[{"name":"钉钉","type":"dingtalk","url":"` + hook.URL + `/robot/send?access_token=tok123","secret":"SECabc","events":["failed","approval"]},
	                    {"name":"通用","type":"webhook","url":"` + hook.URL + `/hook","secret":"k","events":["succeeded"]}]}`
	code, out := doJSON(t, s, "PUT", "/api/settings", body, adminTok)
	if code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	_, out = doJSON(t, s, "GET", "/api/settings", "", adminTok)
	raw, _ := json.Marshal(out)
	if strings.Contains(string(raw), "tok123") || strings.Contains(string(raw), "SECabc") {
		t.Fatalf("设置接口不应回显通知地址与密钥：%s", raw)
	}
	ws := out["notify"].([]any)
	first := ws[0].(map[string]any)
	if first["has_secret"] != true || first["url_hint"] == "" {
		t.Fatalf("%v", first)
	}
	// 修改名称、地址留空：沿用已保存的地址与密钥
	first["name"] = "钉钉群"
	b2, _ := json.Marshal(map[string]any{"notify": []any{first, ws[1]}})
	if code, out := doJSON(t, s, "PUT", "/api/settings", string(b2), adminTok); code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	cur := s.settings.Get().Notify
	if cur[0].Name != "钉钉群" || !strings.Contains(cur[0].URL, "tok123") || cur[0].Secret != "SECabc" {
		t.Fatalf("%+v", cur[0])
	}

	// 钉钉加签
	fixed := time.UnixMilli(1700000000123)
	s.notifier.now = func() time.Time { return fixed }
	if err := s.notifier.send(context.Background(), cur[0], message{Event: EventFailed, Title: "t", Lines: []string{"a"}}); err != nil {
		t.Fatal(err)
	}
	mac := hmac.New(sha256.New, []byte("SECabc"))
	mac.Write([]byte("1700000000123\nSECabc"))
	r := got[len(got)-1]
	if r.URL.Query().Get("timestamp") != "1700000000123" || r.URL.Query().Get("sign") != base64.StdEncoding.EncodeToString(mac.Sum(nil)) || r.URL.Query().Get("access_token") != "tok123" {
		t.Fatalf("钉钉签名不正确：%s", r.URL.RawQuery)
	}
	// 通用 Webhook：HMAC(body)
	if err := s.notifier.send(context.Background(), cur[1], message{Event: EventSucceeded, Title: "t"}); err != nil {
		t.Fatal(err)
	}
	mac = hmac.New(sha256.New, []byte("k"))
	mac.Write([]byte(bodies[len(bodies)-1]))
	if got[len(got)-1].Header.Get("X-Swr-Mirror-Signature") != "sha256="+hex.EncodeToString(mac.Sum(nil)) {
		t.Fatal("通用 Webhook 签名不正确")
	}
	// 飞书加签字段
	fs := Webhook{Type: "feishu", URL: hook.URL + "/feishu", Secret: "fk", Events: []string{"failed"}}
	if err := s.notifier.send(context.Background(), fs, message{Title: "t"}); err != nil {
		t.Fatal(err)
	}
	var fb map[string]any
	_ = json.Unmarshal([]byte(bodies[len(bodies)-1]), &fb)
	mac = hmac.New(sha256.New, []byte("1700000000\nfk"))
	if fb["timestamp"] != "1700000000" || fb["sign"] != base64.StdEncoding.EncodeToString(mac.Sum(nil)) {
		t.Fatalf("飞书签名不正确：%v", fb)
	}
	// 机器人返回错误码
	if err := s.notifier.send(context.Background(), Webhook{Type: "wecom", URL: hook.URL + "/bad"}, message{Title: "t"}); err == nil || !strings.Contains(err.Error(), "310000") {
		t.Fatalf("应返回机器人的错误码：%v", err)
	}
	// 测试接口：表单里地址留空时沿用已保存的
	tb, _ := json.Marshal(map[string]any{"id": cur[1].ID, "type": "webhook", "events": []string{"succeeded"}})
	if code, out := doJSON(t, s, "POST", "/api/settings/notify/test", string(tb), adminTok); code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	// 待审批任务触发 approval 事件（异步发送）
	n := len(got)
	s.settings.Update(func(st *Settings) error { st.Policy.ApproveSubmit = true; return nil })
	doJSON(t, s, "POST", "/api/jobs", `{"input":"nginx:1"}`, submitTok)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		done := len(got) > n
		mu.Unlock()
		if done {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) <= n || !strings.Contains(bodies[len(bodies)-1], "等待审批") {
		t.Fatal("应发送待审批通知")
	}
}

// fakeRegistry 是最小的 Registry：标签列表、HEAD 摘要、按摘要删除。
type fakeRegistry struct {
	mu      sync.Mutex
	tags    map[string]map[string]string // 仓库 → 标签 → 摘要
	deleted []string
}

func (f *fakeRegistry) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := strings.TrimPrefix(r.URL.Path, "/v2/")
	if repo, ok := strings.CutSuffix(p, "/tags/list"); ok {
		var tags []string
		for t := range f.tags[repo] {
			tags = append(tags, t)
		}
		if tags == nil {
			w.WriteHeader(404)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"tags": tags})
		return
	}
	if i := strings.Index(p, "/manifests/"); i > 0 {
		repo, ref := p[:i], p[i+len("/manifests/"):]
		if r.Method == http.MethodDelete {
			for t, d := range f.tags[repo] {
				if d == ref {
					delete(f.tags[repo], t)
					f.deleted = append(f.deleted, repo+":"+t)
				}
			}
			w.WriteHeader(202)
			return
		}
		d, ok := f.tags[repo][ref]
		if !ok {
			w.WriteHeader(404)
			return
		}
		w.Header().Set("Docker-Content-Digest", d)
		w.Header().Set("Content-Type", registry.MediaOCIManifest)
		return
	}
	w.WriteHeader(404)
}

func dg(c byte) string { return "sha256:" + strings.Repeat(string(c), 64) }

func TestSubscriptionTrack(t *testing.T) {
	up := &fakeRegistry{tags: map[string]map[string]string{"library/nginx": {
		"1.25.0": dg('1'), "1.26.0": dg('2'), "1.27.0": dg('3'), "1.27.1": dg('4'), "1.28.0-rc1": dg('5'), "latest": dg('4'),
	}}}
	ups := httptest.NewServer(up)
	defer ups.Close()
	old := upstream.RegistryClient
	upstream.RegistryClient = func(string) *registry.Client {
		c := registry.New(strings.TrimPrefix(ups.URL, "http://"))
		c.Scheme = "http"
		return c
	}
	defer func() { upstream.RegistryClient = old }()

	dst := &fakeRegistry{tags: map[string]map[string]string{"mirror/docker.io/library/nginx": {
		"1.25.0": dg('1'), "1.27.0": dg('3'), "1.26.0-old": dg('9'),
	}}}
	dsts := httptest.NewServer(dst)
	defer dsts.Close()
	s := newAPIServer(t, map[string]string{"REGISTRY": strings.TrimPrefix(dsts.URL, "http://"), "NAMESPACE": "mirror", "REGISTRY_PLAIN_HTTP": "true"})

	if code, _ := doJSON(t, s, "POST", "/api/subscriptions", `{"mode":"track","source":"nginx","interval":"30m"}`, adminTok); code != http.StatusBadRequest {
		t.Fatal("间隔不足 1 小时应报错")
	}
	code, out := doJSON(t, s, "POST", "/api/subscriptions/preview", `{"mode":"track","source":"nginx","match":"1.*","exclude":"*-rc*","keep":2,"interval":"6h"}`, adminTok)
	if code != 200 || !reflect.DeepEqual(out["tags"], []any{"1.27.1", "1.27.0"}) {
		t.Fatalf("%d %v", code, out)
	}
	code, out = doJSON(t, s, "POST", "/api/subscriptions", `{"name":"nginx","mode":"track","source":"nginx","match":"1.*","exclude":"*-rc*","keep":2,"prune":true,"interval":"6h","multi_arch":true}`, adminTok)
	if code != 200 || out["source"] != "docker.io/library/nginx" {
		t.Fatalf("%d %v", code, out)
	}
	sub, _ := s.subs.Get(out["id"].(string))
	ids, msg, err := s.runSubscription(context.Background(), sub)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 {
		t.Fatalf("应创建 1 个任务：%v %s", ids, msg)
	}
	j, _ := s.store.Get(ids[0])
	if j.Input != "docker.io/library/nginx:1.27.1" || j.Status != StatusQueued || !strings.HasPrefix(j.Requester, "订阅") {
		t.Fatalf("%+v", j)
	}
	// 1.25.0 与 1.26.0-old 符合规则、但不在最新 2 个之内：清理
	dst.mu.Lock()
	deleted := append([]string(nil), dst.deleted...)
	dst.mu.Unlock()
	slices.Sort(deleted)
	if !reflect.DeepEqual(deleted, []string{"mirror/docker.io/library/nginx:1.25.0", "mirror/docker.io/library/nginx:1.26.0-old"}) {
		t.Fatalf("清理结果不正确：%v\n%s", deleted, msg)
	}
	// 目标仓库与上游一致后：没有变化
	dst.mu.Lock()
	dst.tags["mirror/docker.io/library/nginx"]["1.27.1"] = dg('4')
	dst.mu.Unlock()
	ids, msg, err = s.runSubscription(context.Background(), sub)
	if err != nil || len(ids) != 0 || !strings.Contains(msg, "没有变化") {
		t.Fatalf("%v %s %v", ids, msg, err)
	}
	// 上游摘要变化：重新同步
	up.mu.Lock()
	up.tags["library/nginx"]["1.27.0"] = dg('7')
	up.mu.Unlock()
	ids, _, _ = s.runSubscription(context.Background(), sub)
	if j, _ := s.store.Get(ids[0]); len(ids) != 1 || j.Input != "docker.io/library/nginx:1.27.0" {
		t.Fatalf("摘要变化应重新同步：%v", ids)
	}
	// 规则写错（上游没有匹配的标签）时报错，且不清理
	bad := sub
	bad.Match = "9.*"
	if _, _, err := s.runSubscription(context.Background(), bad); err == nil {
		t.Fatal("没有匹配的标签时应报错")
	}
	// 定时同步固定条目：摘要相同跳过
	code, out = doJSON(t, s, "POST", "/api/subscriptions", `{"mode":"refresh","items":"nginx:latest","interval":"1d","multi_arch":true}`, adminTok)
	if code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	ref, _ := s.subs.Get(out["id"].(string))
	ids, _, _ = s.runSubscription(context.Background(), ref)
	if len(ids) != 1 {
		t.Fatal("目标仓库没有 latest 时应同步")
	}
	dst.mu.Lock()
	dst.tags["mirror/docker.io/library/nginx"]["latest"] = dg('4')
	dst.mu.Unlock()
	if ids, _, _ = s.runSubscription(context.Background(), ref); len(ids) != 0 {
		t.Fatal("摘要相同应跳过")
	}
	// 列表接口与指标
	if code, out := doJSON(t, s, "GET", "/api/subscriptions", "", ""); code != 200 || len(out["subscriptions"].([]any)) != 2 {
		t.Fatalf("%d %v", code, out)
	}
}

func TestResultsMetricsAndCatalogSizes(t *testing.T) {
	s := newAPIServer(t, nil)
	p := filepath.Join(t.TempDir(), "results.jsonl")
	os.WriteFile(p, []byte(`{"ok":false,"item":"docker.io/library/nginx:1.27","kind":"image","error":"x"}
not json
{"ok":true,"item":"docker.io/library/nginx:1.27","kind":"image","ref":"r/m/docker.io/library/nginx:1.27","digest":"`+dg('a')+`","size":1048576}
{"ok":false,"item":"docker.io/library/bad:1","kind":"image","error":"复制失败"}
`), 0o644)
	res, err := readResults(p)
	if err != nil || len(res) != 2 || !res[0].OK || res[0].Size != 1048576 || res[1].OK {
		t.Fatalf("%v %+v", err, res)
	}
	now := time.Now().UTC()
	start := now.Add(-time.Minute)
	j := &Job{Kind: "image", Input: "docker.io/library/nginx:1.27\ndocker.io/library/bad:1", Origin: "http://x"}
	s.store.Create(j)
	s.store.Update(j.ID, func(j *Job) {
		j.Status, j.Started, j.Finished, j.Results = StatusFailed, &start, &now, res
		j.Results[0].Scan = &ScanResult{Counts: map[string]int{"HIGH": 2}, Warn: true}
	})
	final, _ := s.store.Get(j.ID)
	s.jobDone(final)
	req := httptest.NewRequest("GET", "/metrics", nil)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	text := w.Body.String()
	for _, want := range []string{
		`swr_mirror_build_info{version="test"} 1`,
		`swr_mirror_jobs_finished_total{kind="image",status="failed"} 1`,
		`swr_mirror_items_total{kind="image",result="ok"} 1`,
		`swr_mirror_items_total{kind="image",result="fail"} 1`,
		`swr_mirror_synced_bytes_total{kind="image"} 1.048576e+06`,
		`swr_mirror_vulnerabilities_found_total{severity="HIGH"} 2`,
		`swr_mirror_job_duration_seconds_count{kind="image"} 1`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("缺少指标 %s\n%s", want, text)
		}
	}
	// 部分失败的任务：成功的条目计入清单，并带上大小
	items := s.catalog.fromHistory()
	if len(items) != 1 || items[0].Source != "docker.io/library/nginx" {
		t.Fatalf("%v", items)
	}
	all, _ := s.catalog.Get(context.Background())
	if len(all) != 1 || all[0].Size != 1048576 {
		t.Fatalf("%v", all)
	}
	// 通知内容
	m := jobMessage(EventVuln, final)
	if !strings.Contains(m.Lines[0], "高危 2") {
		t.Fatalf("%v", m.Lines)
	}
}

func TestExtractAndFilesAPI(t *testing.T) {
	s := newAPIServer(t, map[string]string{"READ_AUTH": "true"})
	req := httptest.NewRequest("POST", "/api/extract?name=deploy.yaml", strings.NewReader("containers:\n  - image: nginx:1.27\n"))
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatal("READ_AUTH 时提取也需要令牌")
	}
	req.Header.Set("Authorization", "Bearer "+submitTok)
	req = httptest.NewRequest("POST", "/api/extract?name=deploy.yaml", strings.NewReader("containers:\n  - image: nginx:1.27\n"))
	req.Header.Set("Authorization", "Bearer "+submitTok)
	w = httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "docker.io/library/nginx:1.27") {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	// 任务文件只允许扫描报告与 SBOM
	j := &Job{Kind: "image", Input: "x", Origin: "http://x"}
	s.store.Create(j)
	os.WriteFile(filepath.Join(s.store.Dir(j.ID), "scan-0.json"), []byte(`{}`), 0o644)
	for path, want := range map[string]int{
		"/api/jobs/" + strconv.Itoa(j.ID) + "/files/scan-0.json": 200,
		"/api/jobs/" + strconv.Itoa(j.ID) + "/files/job.json":    404,
		"/api/jobs/" + strconv.Itoa(j.ID) + "/files/log":         404,
	} {
		req := httptest.NewRequest("GET", path, nil)
		req.Header.Set("Authorization", "Bearer "+adminTok)
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, req)
		if w.Code != want {
			t.Errorf("%s：%d，期望 %d", path, w.Code, want)
		}
	}
}
