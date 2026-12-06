package upstream

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/sreyun/docker-registry-mirrors/internal/download"
	"github.com/sreyun/docker-registry-mirrors/internal/registry"
)

func init() { download.Backoff = func(int) time.Duration { return time.Millisecond } }

func TestSimilar(t *testing.T) {
	tags := []string{"5.7", "5.7.4", "5.7.40", "5.7.41", "5.7.44", "8.0", "8.4", "latest", "5.7.44-oracle"}
	got := Similar("5.7.4x", tags, 3)
	if len(got) != 3 || got[0] != "5.7.4" {
		t.Fatalf("Similar tags = %v", got)
	}
	if got := Similar("v0.32.55", []string{"v0.50.1", "v0.32.5", "v0.32.4"}, 2); !reflect.DeepEqual(got, []string{"v0.32.5", "v0.32.4"}) {
		t.Fatalf("Similar releases = %v", got)
	}
	if got := Similar("k9s_linux_amd64.tar.gz", []string{"k9s_Linux_amd64.tar.gz", "k9s_Darwin_arm64.tar.gz", "checksums.sha256"}, 3); len(got) == 0 || got[0] != "k9s_Linux_amd64.tar.gz" {
		t.Fatalf("case-insensitive match should come first: %v", got)
	}
	if got := Similar("nginx", []string{"totally-different-name"}, 3); len(got) != 0 {
		t.Fatalf("unrelated names must not be suggested: %v", got)
	}
}

// fakeHub 模拟 Docker Hub：registry-1 的匿名认证、HEAD 清单、标签列表，以及搜索接口。
func fakeHub(t *testing.T) (*httptest.Server, *httptest.Server) {
	reg := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			fmt.Fprint(w, `{"token":"t"}`)
			return
		}
		if r.Header.Get("Authorization") != "Bearer t" {
			w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer realm="https://%s/token",service="registry.docker.io"`, r.Host))
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/v2/vllm/vllm-openai/manifests/qwen4":
			w.WriteHeader(http.StatusOK)
		case "/v2/vllm/vllm-openai/tags/list":
			fmt.Fprint(w, `{"tags":["latest","qwen4","qwen38","v0.11.2"]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(reg.Close)
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"results":[{"repo_name":"vllm/vllm-openai"},{"repo_name":"someone/vllm-openai-fork"},{"repo_name":"lmcache/vllm-openai"}]}`)
	}))
	t.Cleanup(hub.Close)
	RegistryClient = func(string) *registry.Client {
		c := registry.New(strings.TrimPrefix(reg.URL, "https://"))
		c.HTTP = reg.Client()
		return c
	}
	DockerHubSearch = hub.URL + "/"
	return reg, hub
}

func TestCheckImage(t *testing.T) {
	fakeHub(t)
	ctx := context.Background()
	if r := CheckImage(ctx, "docker.io/vllm/vllm-openai:qwen4"); !r.OK {
		t.Fatalf("existing image: %+v", r)
	}
	r := CheckImage(ctx, "docker.io/vllm/vllm-openai:qwen99")
	if r.OK || r.Unknown || !strings.Contains(r.Reason, "标签") || len(r.Suggestions) == 0 || r.Suggestions[0] != "docker.io/vllm/vllm-openai:qwen38" {
		t.Fatalf("missing tag: %+v", r)
	}
	r = CheckImage(ctx, "docker.io/library/vllm-openai:qwen4")
	want := []string{"docker.io/vllm/vllm-openai:qwen4", "docker.io/lmcache/vllm-openai:qwen4"}
	if r.OK || !strings.Contains(r.Reason, "用户名/镜像名") || !reflect.DeepEqual(r.Suggestions, want) {
		t.Fatalf("missing official image: %+v", r)
	}
}

func TestCheckImageUnreachable(t *testing.T) {
	RegistryClient = func(string) *registry.Client { return registry.New("127.0.0.1:1") }
	defer func() { RegistryClient = func(host string) *registry.Client { return registry.New(host) } }()
	old := download.MaxAttempts
	download.MaxAttempts = 1
	defer func() { download.MaxAttempts = old }()
	if r := CheckImage(context.Background(), "docker.io/library/nginx:1"); !r.Unknown {
		t.Fatalf("network failure must be Unknown, got %+v", r)
	}
}

func TestCheckHF(t *testing.T) {
	commit := strings.Repeat("a", 40)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/models/Qwen/Qwen3-0.6B/revision/main":
			fmt.Fprintf(w, `{"sha":%q,"siblings":[]}`, commit)
		case r.URL.Path == "/api/models":
			fmt.Fprint(w, `[{"id":"Qwen/Qwen3-0.6B"},{"id":"Qwen/Qwen3-0.6B-Base"},{"id":"other/unrelated-model"}]`)
		default:
			w.WriteHeader(http.StatusUnauthorized) // HuggingFace 对不存在的仓库返回 401
		}
	}))
	defer srv.Close()
	HFEndpoint = srv.URL
	if r := CheckHF(context.Background(), "Qwen/Qwen3-0.6B", "main"); !r.OK {
		t.Fatalf("existing model: %+v", r)
	}
	r := CheckHF(context.Background(), "Qwen/Qwen3-0.6b", "main")
	if r.OK || r.Unknown || len(r.Suggestions) == 0 || r.Suggestions[0] != "huggingface.co/Qwen/Qwen3-0.6B" {
		t.Fatalf("misspelled model: %+v", r)
	}
}

func TestRegistryHostMirror(t *testing.T) {
	for _, c := range []struct{ env, host, want string }{
		{"", "docker.io", "registry-1.docker.io"},
		{"https://docker.1ms.run/", "docker.io", "docker.1ms.run"},
		{"docker.1ms.run", "ghcr.io", "ghcr.io"},
		{"mirror.example.com/v", "docker.io", "registry-1.docker.io"}, // 带路径的镜像源不支持直接访问
	} {
		t.Setenv("DOCKERHUB_MIRROR", c.env)
		if got := RegistryHost(c.host); got != c.want {
			t.Errorf("DOCKERHUB_MIRROR=%q RegistryHost(%q) = %q, want %q", c.env, c.host, got, c.want)
		}
	}
}
