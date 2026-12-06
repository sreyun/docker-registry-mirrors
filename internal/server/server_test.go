package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestParseOutputs(t *testing.T) {
	p := filepath.Join(t.TempDir(), "out")
	os.WriteFile(p, []byte("allowed=true\nimages<<IMAGES_ab\ndocker.io/library/nginx:1.27\nghcr.io/a/b:v1\nIMAGES_ab\nx=a=b\n"), 0o644)
	got, err := parseOutputs(p)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"allowed": "true", "images": "docker.io/library/nginx:1.27\nghcr.io/a/b:v1", "x": "a=b"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q", got)
	}
	os.WriteFile(p, []byte("images<<EOF\nnginx\n"), 0o644)
	if _, err := parseOutputs(p); err == nil {
		t.Fatal("缺少结束标记应报错")
	}
	if got, err := parseOutputs(filepath.Join(t.TempDir(), "none")); err != nil || len(got) != 0 {
		t.Fatal("文件不存在时应返回空结果")
	}
}

func TestSplitInput(t *testing.T) {
	groups, order, skipped := splitInput("nginx:1.27, vllm/vllm-openai # 注释\nhuggingface.co/Qwen/Qwen3-0.6B\n" +
		"https://github.com/jqlang/jq/releases/download/jq-1.8.2/jq-linux-amd64 nginx:1.27\n$(id)")
	if !reflect.DeepEqual(order, []string{"image", "hf", "file"}) {
		t.Fatalf("order = %v", order)
	}
	if !reflect.DeepEqual(groups["image"], []string{"docker.io/library/nginx:1.27", "docker.io/vllm/vllm-openai:latest"}) {
		t.Fatalf("image = %v", groups["image"])
	}
	if groups["hf"][0] != "huggingface.co/Qwen/Qwen3-0.6B" || len(groups["file"]) != 1 {
		t.Fatalf("groups = %v", groups)
	}
	if len(skipped) != 1 || !strings.HasPrefix(skipped[0], "$(id)") {
		t.Fatalf("skipped = %v", skipped)
	}
	_, _, skipped = splitInput(strings.Repeat("nginx ", maxInputItems+5))
	if len(skipped) != 1 {
		t.Fatalf("超过上限应提示：%v", skipped)
	}
}

func TestPublicRegistry(t *testing.T) {
	c := &Config{Registry: "registry:5000", Namespace: "mirror", PlainHTTP: true, PublicPlain: true}
	for host, want := range map[string]string{
		"192.168.1.10:8080": "192.168.1.10:5000",
		"mirror.lan":        "mirror.lan:5000",
		"[::1]:8080":        "[::1]:5000",
		"bad host!":         "registry:5000",
	} {
		if got := c.publicRegistry(host); got != want {
			t.Errorf("publicRegistry(%q) = %q，期望 %q", host, got, want)
		}
	}
	if got := c.mirror("10.0.0.2:8080"); got != "http://10.0.0.2:5000/mirror" {
		t.Errorf("mirror = %q", got)
	}
	c.PublicPort = "15000"
	if got := c.publicRegistry("10.0.0.2:8080"); got != "10.0.0.2:15000" {
		t.Errorf("应使用 REGISTRY_PORT：%q", got)
	}
	c.PublicRegistry = "hub.example.com"
	if got := c.publicRegistry("10.0.0.2:8080"); got != "hub.example.com" {
		t.Errorf("配置了 PUBLIC_REGISTRY 时应直接使用：%q", got)
	}
	c = &Config{Registry: "harbor.example.com", Namespace: "mirror"}
	if got := c.publicRegistry("10.0.0.2:8080"); got != "harbor.example.com" {
		t.Errorf("域名形式的仓库不应改写：%q", got)
	}
}

func TestSWRLogin(t *testing.T) {
	u, p := swrLogin("swr.cn-north-4.myhuaweicloud.com", "AK", "SK")
	if u != "cn-north-4@AK" || len(p) != 64 {
		t.Fatalf("%s %s", u, p)
	}
}

func TestClassifyRepo(t *testing.T) {
	for name, want := range map[string][2]string{
		"docker.io/library/nginx":          {"image", "docker.io/library/nginx"},
		"registry.ollama.ai/library/qwen3": {"model", "registry.ollama.ai/library/qwen3"},
		"models/huggingface.co/qwen/qwen3": {"hf", "huggingface.co/qwen/qwen3"},
		"files/github.com/jqlang/jq":       {"file", "github.com/jqlang/jq"},
		"localhost:5000/app":               {"image", "localhost:5000/app"},
		"my-own-app":                       {"", ""},
		"team/app":                         {"", ""},
	} {
		kind, src, ok := classifyRepo(name)
		if kind != want[0] || src != want[1] || ok != (want[0] != "") {
			t.Errorf("classifyRepo(%q) = %q %q %v", name, kind, src, ok)
		}
	}
}

// 假的同步脚本：按 GitHub 工作流的约定读写环境变量，用来验证任务的完整流程。
const fakeScript = `#!/usr/bin/env bash
set -euo pipefail
case $1 in
prepare)
  if [ "$INPUT_IMAGES" = "docker.io/library/bad:1" ]; then
    printf '上游不存在\n\n' >> "$GITHUB_STEP_SUMMARY"; echo allowed=false >> "$GITHUB_OUTPUT"; exit 0
  fi
  { echo allowed=true; echo 'images<<D'; echo "$INPUT_IMAGES"; echo D; } >> "$GITHUB_OUTPUT" ;;
sync)
  if [ "$IMAGES" = "docker.io/library/slow:1" ]; then sleep 30; fi
  echo "同步 $IMAGES → $REGISTRY/$NAMESPACE（$GITHUB_EVENT_NAME）"
  printf '### ✅ %s\n令牌：%s 拉取：%s 架构：%s\n' "$IMAGES" "${ADMIN_TOKEN:-无}" "$PUBLIC_REGISTRY" "$MULTI_ARCH" >> "$GITHUB_STEP_SUMMARY"
  [ "$IMAGES" != "docker.io/library/fail:1" ] ;;
esac
`

func newTestServer(t *testing.T) (*Server, context.CancelFunc) {
	t.Helper()
	if _, err := exec.LookPath("bash"); err != nil || runtime.GOOS == "windows" {
		t.Skip("需要 Linux / macOS 的 bash（同步服务运行在 Linux 容器中）")
	}
	dir := t.TempDir()
	scripts := filepath.Join(dir, "scripts")
	os.MkdirAll(scripts, 0o755)
	os.WriteFile(filepath.Join(scripts, "sync-image.sh"), []byte(fakeScript), 0o755)
	t.Setenv("ADMIN_TOKEN", "secret-token-123")
	t.Setenv("REGISTRY", "registry:5000")
	t.Setenv("REGISTRY_PLAIN_HTTP", "true")
	t.Setenv("REGISTRY_USERNAME", "u")
	t.Setenv("REGISTRY_PASSWORD", "p")
	t.Setenv("DATA_DIR", filepath.Join(dir, "data"))
	t.Setenv("SCRIPTS_DIR", scripts)
	t.Setenv("DOCKERHUB_MIRROR", "https://docker.m.example.com")
	cfg, err := LoadConfig("test")
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.runner.Start(ctx)
	return s, cancel
}

func call(t *testing.T, s *Server, method, path, body string, auth bool) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = "10.1.2.3:8080"
	if auth {
		req.Header.Set("Authorization", "Bearer secret-token-123")
	}
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func waitStatus(t *testing.T, s *Server, id int, want string) Job {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if j, _ := s.store.Get(id); j.Status == want {
			return j
		}
		time.Sleep(50 * time.Millisecond)
	}
	j, _ := s.store.Get(id)
	lg, _, _ := s.store.ReadFile(id, "log", 0, 0)
	rp, _, _ := s.store.ReadFile(id, "report.md", 0, 0)
	t.Fatalf("任务 #%d 状态 %s，期望 %s\n日志：%s\n结果：%s", id, j.Status, want, lg, rp)
	return j
}

func TestJobFlow(t *testing.T) {
	s, cancel := newTestServer(t)
	defer cancel()

	if code, _ := call(t, s, "POST", "/api/jobs", `{"input":"nginx"}`, false); code != http.StatusUnauthorized {
		t.Fatalf("没有令牌应拒绝：%d", code)
	}
	code, cfg := call(t, s, "GET", "/api/config", "", false)
	if code != 200 || cfg["mirror"] != "http://10.1.2.3:5000/mirror" {
		t.Fatalf("config = %d %v", code, cfg)
	}

	code, out := call(t, s, "POST", "/api/jobs", `{"input":"nginx:1.27","multi_arch":false}`, true)
	if code != http.StatusCreated {
		t.Fatalf("创建任务：%d %v", code, out)
	}
	id := int(out["jobs"].([]any)[0].(map[string]any)["id"].(float64))
	j := waitStatus(t, s, id, StatusSucceeded)
	if !reflect.DeepEqual(j.Items, []string{"docker.io/library/nginx:1.27"}) {
		t.Fatalf("items = %v", j.Items)
	}
	_, detail := call(t, s, "GET", "/api/jobs/1", "", false)
	report := detail["report"].(string)
	for _, want := range []string{"### ✅ docker.io/library/nginx:1.27", "令牌：无", "拉取：10.1.2.3:5000", "架构：system"} {
		if !strings.Contains(report, want) {
			t.Fatalf("结果缺少 %q：\n%s", want, report)
		}
	}
	_, lg := call(t, s, "GET", "/api/jobs/1/log", "", false)
	if !strings.Contains(lg["text"].(string), "registry:5000/mirror（local）") || lg["done"] != true {
		t.Fatalf("log = %v", lg)
	}

	// 凭据与 registries.conf
	b, _ := os.ReadFile(filepath.Join(s.cfg.DataDir, "auth", "config.json"))
	if !strings.Contains(string(b), `"registry:5000"`) || !strings.Contains(string(b), "dTpw") {
		t.Fatalf("config.json = %s", b)
	}
	b, _ = os.ReadFile(filepath.Join(s.cfg.DataDir, "config", "containers", "registries.conf"))
	if !strings.Contains(string(b), "insecure = true") || !strings.Contains(string(b), `location = "docker.m.example.com"`) {
		t.Fatalf("registries.conf = %s", b)
	}

	// 上游不存在：prepare 拒绝；同步失败；重试生成新任务
	_, out = call(t, s, "POST", "/api/jobs", `{"input":"bad:1"}`, true)
	waitStatus(t, s, 2, StatusFailed)
	_, detail = call(t, s, "GET", "/api/jobs/2", "", false)
	if !strings.Contains(detail["report"].(string), "上游不存在") {
		t.Fatalf("report = %v", detail["report"])
	}
	call(t, s, "POST", "/api/jobs", `{"input":"fail:1"}`, true)
	waitStatus(t, s, 3, StatusFailed)
	code, out = call(t, s, "POST", "/api/jobs/3/retry", "", true)
	if code != http.StatusCreated {
		t.Fatalf("retry = %d %v", code, out)
	}
	waitStatus(t, s, 4, StatusFailed)

	// 取消运行中的任务
	call(t, s, "POST", "/api/jobs", `{"input":"slow:1"}`, true)
	waitStatus(t, s, 5, StatusRunning)
	time.Sleep(300 * time.Millisecond)
	if code, out := call(t, s, "POST", "/api/jobs/5/cancel", "", true); code != 200 {
		t.Fatalf("cancel = %d %v", code, out)
	}
	waitStatus(t, s, 5, StatusCanceled)

	// 无效输入
	if code, out := call(t, s, "POST", "/api/jobs", `{"input":"$(id) a|b ../x"}`, true); code != http.StatusBadRequest {
		t.Fatalf("无效输入应返回 400：%d %v", code, out)
	}

	// 清单：registry:5000 无法访问 → 按任务记录生成
	_, idx := call(t, s, "GET", "/api/index.json", "", false)
	items := idx["images"].([]any)
	if idx["source"] != "history" || len(items) != 1 || items[0].(map[string]any)["source"] != "docker.io/library/nginx" {
		t.Fatalf("index = %v", idx)
	}

	// 页面与静态文件
	req := httptest.NewRequest("GET", "/", nil)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "swr-mirror") || w.Header().Get("Content-Security-Policy") == "" {
		t.Fatalf("首页 = %d", w.Code)
	}
	req = httptest.NewRequest("GET", "/tools/..%2fetc%2fpasswd", nil)
	w = httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("工具目录不应允许路径穿越：%d", w.Code)
	}
}

func TestRestartRequeue(t *testing.T) {
	s, cancel := newTestServer(t)
	cancel()
	j := &Job{Kind: "image", Input: "docker.io/library/nginx:1", Origin: "http://x"}
	if err := s.store.Create(j); err != nil {
		t.Fatal(err)
	}
	s.store.Update(j.ID, func(j *Job) { j.Status = StatusRunning })

	cfg, _ := LoadConfig("test")
	s2, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	s2.runner.Start(ctx)
	waitStatus(t, s2, j.ID, StatusSucceeded)
}

func TestCatalogFromRegistry(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/v2/_catalog", func(w http.ResponseWriter, r *http.Request) {
		if u, p, _ := r.BasicAuth(); u != "u" || p != "p" {
			w.Header().Set("WWW-Authenticate", `Basic realm="x"`)
			w.WriteHeader(401)
			return
		}
		if r.URL.Query().Get("last") == "" {
			w.Header().Set("Link", `</v2/_catalog?last=m&n=1000>; rel="next"`)
			w.Write([]byte(`{"repositories":["mirror/docker.io/library/nginx","mirror/own-app","other/docker.io/x"]}`))
			return
		}
		w.Write([]byte(`{"repositories":["mirror/models/huggingface.co/qwen/qwen3","mirror/files/github.com/jqlang/jq"]}`))
	})
	mux.HandleFunc("/v2/", func(w http.ResponseWriter, r *http.Request) {
		if u, _, _ := r.BasicAuth(); u != "u" {
			w.Header().Set("WWW-Authenticate", `Basic realm="x"`)
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/v2/mirror/docker.io/library/nginx/tags/list":
			w.Write([]byte(`{"tags":["1.27","1.26"]}`))
		case "/v2/mirror/models/huggingface.co/qwen/qwen3/tags/list":
			w.Write([]byte(`{"tags":["main"]}`))
		default:
			w.Write([]byte(`{"tags":null}`))
		}
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()
	c := &catalog{cfg: &Config{Registry: strings.TrimPrefix(ts.URL, "http://"), Namespace: "mirror", PlainHTTP: true, Username: "u", Password: "p"}}
	items, src := c.Get(context.Background())
	if src != "registry" || len(items) != 2 {
		t.Fatalf("%s %v", src, items)
	}
	if items[0].Kind != "hf" || items[1].Source != "docker.io/library/nginx" || !reflect.DeepEqual(items[1].Tags, []string{"1.26", "1.27"}) {
		t.Fatalf("%v", items)
	}
}

func TestPublicScheme(t *testing.T) {
	t.Setenv("REGISTRY", "registry:5000")
	t.Setenv("REGISTRY_PLAIN_HTTP", "true")
	for pub, want := range map[string]string{
		"":                        "http://10.0.0.2:5000/mirror",
		"https://hub.example.com": "hub.example.com/mirror",
		"http://10.0.0.9:5000":    "http://10.0.0.9:5000/mirror",
		"hub.example.com":         "http://hub.example.com/mirror",
	} {
		t.Setenv("PUBLIC_REGISTRY", pub)
		c, err := LoadConfig("test")
		if err != nil {
			t.Fatal(err)
		}
		if got := c.mirror("10.0.0.2:8080"); got != want {
			t.Errorf("PUBLIC_REGISTRY=%q：mirror = %q，期望 %q", pub, got, want)
		}
		if !c.PlainHTTP {
			t.Error("推送目标仍应走 HTTP")
		}
	}
}
