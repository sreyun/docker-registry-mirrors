package registry

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sreyun/docker-registry-mirrors/internal/download"
)

func init() { download.Backoff = func(int) time.Duration { return time.Millisecond } }

type fakeRegistry struct {
	srv       *httptest.Server
	obs       *httptest.Server
	blob      []byte
	digest    string
	rangeHits atomic.Int32
	blobHits  atomic.Int32
}

func newFake(t *testing.T, blobSize int) *fakeRegistry {
	f := &fakeRegistry{blob: []byte(strings.Repeat("w", blobSize))}
	for i := range f.blob {
		f.blob[i] = byte('a' + i%26)
	}
	sum := sha256.Sum256(f.blob)
	f.digest = "sha256:" + hex.EncodeToString(sum[:])
	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("scope") != "repository:ns/app:pull" || r.URL.Query().Get("service") != "fake" {
			w.WriteHeader(http.StatusUnauthorized) // SWR：仓库不存在时换 token 就失败
			return
		}
		fmt.Fprint(w, `{"token":"tok123"}`)
	})
	mux.HandleFunc("/v2/", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok123" {
			repo := strings.SplitN(strings.TrimPrefix(r.URL.Path, "/v2/"), "/manifests/", 2)[0]
			repo = strings.SplitN(repo, "/blobs/", 2)[0]
			w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer realm="%s/token",service="fake",scope="repository:%s:pull"`, f.srv.URL, repo))
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.URL.Path == "/v2/ns/app/manifests/v1":
			w.Header().Set("Content-Type", MediaOCIManifest)
			fmt.Fprintf(w, `{"mediaType":%q,"layers":[{"mediaType":"application/octet-stream","digest":%q,"size":%d,"annotations":{"org.opencontainers.image.title":"w.bin"}}]}`,
				MediaOCIManifest, f.digest, len(f.blob))
		case r.URL.Path == "/v2/ns/app/blobs/"+f.digest:
			f.blobHits.Add(1)
			// 模拟 SWR：blob 跳转到另一个域名上对象存储的预签名地址
			http.Redirect(w, r, f.obs.URL+"/obs/blob?sig=secret", http.StatusTemporaryRedirect)
		default:
			http.NotFound(w, r)
		}
	})
	obs := http.NewServeMux()
	obs.HandleFunc("/obs/blob", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			http.Error(w, "auth header must not reach object storage", http.StatusBadRequest)
			return
		}
		start, end := 0, len(f.blob)-1
		if rg := r.Header.Get("Range"); rg != "" {
			f.rangeHits.Add(1)
			a, b, _ := strings.Cut(strings.TrimPrefix(rg, "bytes="), "-")
			start, _ = strconv.Atoi(a)
			if b != "" {
				end, _ = strconv.Atoi(b)
			}
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(f.blob)))
			w.WriteHeader(http.StatusPartialContent)
		}
		w.Write(f.blob[start : end+1])
	})
	f.srv = httptest.NewTLSServer(mux)
	t.Cleanup(f.srv.Close)
	// 对象存储用不同的主机名（localhost 而不是 127.0.0.1），跨域跳转时 Go 会去掉 Authorization
	f.obs = httptest.NewServer(obs)
	f.obs.URL = strings.Replace(f.obs.URL, "127.0.0.1", "localhost", 1)
	t.Cleanup(f.obs.Close)
	return f
}

func (f *fakeRegistry) client() *Client {
	c := New(strings.TrimPrefix(f.srv.URL, "https://"))
	c.HTTP = f.srv.Client()
	return c
}

func TestManifestWithChallenge(t *testing.T) {
	f := newFake(t, 1000)
	m, _, err := f.client().GetManifest("ns/app", "v1")
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Layers) != 1 || m.Layers[0].Annotations["org.opencontainers.image.title"] != "w.bin" {
		t.Fatalf("unexpected manifest: %+v", m)
	}
	if _, _, err := f.client().GetManifest("ns/app", "missing"); err != ErrNotFound {
		t.Fatalf("missing tag: want ErrNotFound, got %v", err)
	}
	// 仓库不存在：换 token 时 401，也应视为不存在
	if _, _, err := f.client().GetManifest("ns/other", "v1"); err != ErrNotFound {
		t.Fatalf("missing repo: want ErrNotFound, got %v", err)
	}
}

func TestDownloadThroughRedirectParallel(t *testing.T) {
	f := newFake(t, 300_000)
	c := f.client()
	dst := filepath.Join(t.TempDir(), "w.bin")
	d := Descriptor{Digest: f.digest, Size: int64(len(f.blob))}
	opt := download.Options{Conns: 3, ChunkSize: 64 << 10, MinParallel: 100_000}
	if _, err := c.Download(context.Background(), "ns/app", d, dst, opt); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(dst); string(got) != string(f.blob) {
		t.Fatal("content mismatch")
	}
	// 5 个分段：每段都重新请求 blob 接口拿跳转地址（预签名地址有时效）
	if f.blobHits.Load() != 5 || f.rangeHits.Load() != 5 {
		t.Fatalf("blob requests %d, range requests %d; want 5 / 5", f.blobHits.Load(), f.rangeHits.Load())
	}
	if skipped, err := c.Download(context.Background(), "ns/app", d, dst, opt); err != nil || !skipped {
		t.Fatalf("second download: skipped=%v err=%v", skipped, err)
	}
}
