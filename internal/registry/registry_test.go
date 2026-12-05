package registry

import (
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
)

type fakeRegistry struct {
	srv       *httptest.Server
	blob      []byte
	digest    string
	rangeHits atomic.Int32
	noRange   bool
}

func newFake(t *testing.T) *fakeRegistry {
	f := &fakeRegistry{blob: []byte(strings.Repeat("model-weights-", 5000))}
	sum := sha256.Sum256(f.blob)
	f.digest = "sha256:" + hex.EncodeToString(sum[:])
	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("scope") != "repository:ns/app:pull" || r.URL.Query().Get("service") != "fake" {
			http.Error(w, "bad scope", http.StatusBadRequest)
			return
		}
		fmt.Fprint(w, `{"token":"tok123"}`)
	})
	mux.HandleFunc("/v2/", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok123" {
			w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer realm="%s/token",service="fake",scope="repository:ns/app:pull"`, f.srv.URL))
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.URL.Path == "/v2/ns/app/manifests/v1":
			w.Header().Set("Content-Type", MediaOCIManifest)
			fmt.Fprintf(w, `{"mediaType":%q,"layers":[{"mediaType":"application/octet-stream","digest":%q,"size":%d,"annotations":{"org.opencontainers.image.title":"w.bin"}}]}`,
				MediaOCIManifest, f.digest, len(f.blob))
		case r.URL.Path == "/v2/ns/app/blobs/"+f.digest:
			start := 0
			if rg := r.Header.Get("Range"); rg != "" && !f.noRange {
				f.rangeHits.Add(1)
				start, _ = strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(rg, "bytes="), "-"))
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, len(f.blob)-1, len(f.blob)))
				w.WriteHeader(http.StatusPartialContent)
			}
			w.Write(f.blob[start:])
		default:
			http.NotFound(w, r)
		}
	})
	f.srv = httptest.NewTLSServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeRegistry) client() *Client {
	c := New(strings.TrimPrefix(f.srv.URL, "https://"))
	c.HTTP = f.srv.Client()
	return c
}

func TestManifestWithChallenge(t *testing.T) {
	f := newFake(t)
	m, _, err := f.client().GetManifest("ns/app", "v1")
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Layers) != 1 || m.Layers[0].Annotations["org.opencontainers.image.title"] != "w.bin" {
		t.Fatalf("unexpected manifest: %+v", m)
	}
	if _, _, err := f.client().GetManifest("ns/app", "missing"); err != ErrNotFound {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func TestDownloadResumeAndSkip(t *testing.T) {
	f := newFake(t)
	c := f.client()
	dst := filepath.Join(t.TempDir(), "sub", "w.bin")
	d := Descriptor{Digest: f.digest, Size: int64(len(f.blob))}

	// 模拟上次下载到一半
	os.MkdirAll(filepath.Dir(dst), 0o755)
	os.WriteFile(dst+".partial", f.blob[:1000], 0o644)
	var seen int64
	skipped, err := c.Download("ns/app", d, dst, func(n int64) { seen += n })
	if err != nil || skipped {
		t.Fatalf("download: skipped=%v err=%v", skipped, err)
	}
	if f.rangeHits.Load() != 1 {
		t.Fatalf("expected a Range request, got %d", f.rangeHits.Load())
	}
	if got, _ := os.ReadFile(dst); string(got) != string(f.blob) || seen != int64(len(f.blob)) {
		t.Fatalf("content mismatch (progress %d)", seen)
	}
	if _, err := os.Stat(dst + ".partial"); !os.IsNotExist(err) {
		t.Fatal("partial file should be gone")
	}
	// 再次下载：已存在且校验通过，应跳过
	if skipped, err := c.Download("ns/app", d, dst, nil); err != nil || !skipped {
		t.Fatalf("second download: skipped=%v err=%v", skipped, err)
	}
}

func TestDownloadWithoutRangeSupport(t *testing.T) {
	f := newFake(t)
	f.noRange = true
	dst := filepath.Join(t.TempDir(), "w.bin")
	os.WriteFile(dst+".partial", []byte("garbage-prefix"), 0o644)
	if _, err := f.client().Download("ns/app", Descriptor{Digest: f.digest, Size: int64(len(f.blob))}, dst, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(dst); string(got) != string(f.blob) {
		t.Fatal("content mismatch")
	}
}

func TestDownloadDigestMismatch(t *testing.T) {
	f := newFake(t)
	dst := filepath.Join(t.TempDir(), "w.bin")
	bad := Descriptor{Digest: "sha256:" + strings.Repeat("0", 64), Size: int64(len(f.blob))}
	if _, err := f.client().Download("ns/app", bad, dst, nil); err == nil {
		t.Fatal("want error for missing / mismatching blob")
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatal("destination must not be created on failure")
	}
}
