package download

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func init() { Backoff = func(int) time.Duration { return time.Millisecond } }

func testData(n int) ([]byte, string) {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i * 7 % 251)
	}
	sum := sha256.Sum256(b)
	return b, hex.EncodeToString(sum[:])
}

// server 模拟一个下载源：可设置前若干次请求返回 503、在响应中途断开、不支持 Range。
type server struct {
	data      []byte
	noRange   bool
	fail503   atomic.Int32 // 剩余要返回 503 的次数
	cutAfter  int          // >0 时，每个响应只写这么多字节后断开（模拟连接被重置）
	cutBudget atomic.Int32 // 剩余要断开的次数
	requests  atomic.Int32
	srv       *httptest.Server
}

func newServer(t *testing.T, data []byte) *server {
	s := &server{data: data}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.requests.Add(1)
		if s.fail503.Add(-1) >= 0 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		start, end := 0, len(s.data)-1
		status := http.StatusOK
		if rg := r.Header.Get("Range"); rg != "" && !s.noRange {
			a, b, _ := strings.Cut(strings.TrimPrefix(rg, "bytes="), "-")
			start, _ = strconv.Atoi(a)
			if b != "" {
				end, _ = strconv.Atoi(b)
			}
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(s.data)))
			status = http.StatusPartialContent
		}
		body := s.data[start : end+1]
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		w.WriteHeader(status)
		if s.cutAfter > 0 && len(body) > s.cutAfter && s.cutBudget.Add(-1) >= 0 {
			w.Write(body[:s.cutAfter])
			if hj, ok := w.(http.Hijacker); ok { // 写到一半直接断开连接
				conn, _, _ := hj.Hijack()
				conn.Close()
			}
			return
		}
		w.Write(body)
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *server) open() OpenFunc {
	return func(ctx context.Context, start, end int64) (*http.Response, error) {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, s.srv.URL, nil)
		if end >= 0 {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
		} else if start > 0 {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-", start))
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode >= 300 {
			resp.Body.Close()
			if resp.StatusCode == http.StatusNotFound {
				return nil, ErrNotFound
			}
			return nil, NewHTTPError(resp)
		}
		return resp, nil
	}
}

func check(t *testing.T, path string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || string(got) != string(want) {
		t.Fatalf("content mismatch (err=%v, len=%d want %d)", err, len(got), len(want))
	}
	for _, leftover := range []string{path + ".partial", path + ".partial.chunks"} {
		if _, err := os.Stat(leftover); !os.IsNotExist(err) {
			t.Fatalf("%s should be removed", leftover)
		}
	}
}

func TestSingleWithTransientErrors(t *testing.T) {
	data, sum := testData(50_000)
	s := newServer(t, data)
	s.fail503.Store(2)  // 先返回两次 503
	s.cutAfter = 10_000 // 然后两次在中途断开，靠 Range 续传
	s.cutBudget.Store(2)
	dst := filepath.Join(t.TempDir(), "f.bin")
	var progress atomic.Int64
	if _, err := File(context.Background(), dst, int64(len(data)), sum, s.open(), Options{OnBytes: func(n int64) { progress.Add(n) }}); err != nil {
		t.Fatal(err)
	}
	check(t, dst, data)
	if progress.Load() != int64(len(data)) {
		t.Fatalf("progress %d, want %d", progress.Load(), len(data))
	}
}

func TestParallelResumeFromSidecar(t *testing.T) {
	data, sum := testData(1_000_000)
	s := newServer(t, data)
	dst := filepath.Join(t.TempDir(), "f.bin")
	opt := Options{Conns: 4, ChunkSize: 100_000, MinParallel: 200_000}
	// 模拟上次已完成第 0、3 段（其余内容是垃圾）
	part := make([]byte, len(data))
	copy(part[0:100_000], data[0:100_000])
	copy(part[300_000:400_000], data[300_000:400_000])
	os.WriteFile(dst+".partial", part, 0o644)
	os.WriteFile(dst+".partial.chunks", []byte(`{"size":1000000,"chunk":100000,"done":[true,false,false,true,false,false,false,false,false,false]}`), 0o644)
	if _, err := File(context.Background(), dst, int64(len(data)), sum, s.open(), opt); err != nil {
		t.Fatal(err)
	}
	check(t, dst, data)
	if got := s.requests.Load(); got != 8 {
		t.Fatalf("requests %d, want 8 (only unfinished chunks)", got)
	}
}

func TestParallelFallsBackWithoutRange(t *testing.T) {
	data, sum := testData(500_000)
	s := newServer(t, data)
	s.noRange = true
	dst := filepath.Join(t.TempDir(), "f.bin")
	if _, err := File(context.Background(), dst, int64(len(data)), sum, s.open(), Options{Conns: 4, ChunkSize: 100_000, MinParallel: 200_000}); err != nil {
		t.Fatal(err)
	}
	check(t, dst, data)
}

func TestParallelWithCuts(t *testing.T) {
	data, sum := testData(800_000)
	s := newServer(t, data)
	s.cutAfter = 30_000
	s.cutBudget.Store(5)
	dst := filepath.Join(t.TempDir(), "f.bin")
	if _, err := File(context.Background(), dst, int64(len(data)), sum, s.open(), Options{Conns: 3, ChunkSize: 100_000, MinParallel: 200_000}); err != nil {
		t.Fatal(err)
	}
	check(t, dst, data)
}

// 连接停住但不断开（跨境链路常见）：空闲超时后断开重连并续传，而不是一直挂着。
func TestStalledConnectionIsRetried(t *testing.T) {
	data, sum := testData(400_000)
	var stalls atomic.Int32
	stalls.Store(2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start, end := 0, len(data)-1
		if rg := r.Header.Get("Range"); rg != "" {
			a, b, _ := strings.Cut(strings.TrimPrefix(rg, "bytes="), "-")
			start, _ = strconv.Atoi(a)
			if b != "" {
				end, _ = strconv.Atoi(b)
			}
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(data)))
			w.WriteHeader(http.StatusPartialContent)
		}
		body := data[start : end+1]
		if len(body) > 20_000 && stalls.Add(-1) >= 0 {
			w.Write(body[:20_000])
			w.(http.Flusher).Flush()
			<-r.Context().Done() // 停住，直到客户端断开
			return
		}
		w.Write(body)
	}))
	defer srv.Close()
	s := &server{srv: srv}
	for _, opt := range []Options{
		{IdleTimeout: 200 * time.Millisecond},
		{IdleTimeout: 200 * time.Millisecond, Conns: 3, ChunkSize: 100_000, MinParallel: 200_000},
	} {
		stalls.Store(2)
		dst := filepath.Join(t.TempDir(), "f.bin")
		done := make(chan error, 1)
		go func() { _, err := File(context.Background(), dst, int64(len(data)), sum, s.open(), opt); done <- err }()
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("download hung on a stalled connection")
		}
		check(t, dst, data)
	}
}

func TestDigestMismatchAndNotFoundAreNotRetried(t *testing.T) {
	data, _ := testData(20_000)
	s := newServer(t, data)
	dst := filepath.Join(t.TempDir(), "f.bin")
	_, err := File(context.Background(), dst, int64(len(data)), strings.Repeat("0", 64), s.open(), Options{})
	if !errors.Is(err, ErrDigestMismatch) {
		t.Fatalf("want digest mismatch, got %v", err)
	}
	if s.requests.Load() != 1 {
		t.Fatalf("digest mismatch must not be retried, got %d requests", s.requests.Load())
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatal("destination must not exist after mismatch")
	}

	notFound := func(ctx context.Context, start, end int64) (*http.Response, error) { return nil, ErrNotFound }
	var calls int
	_, err = File(context.Background(), dst, 10, "", func(ctx context.Context, a, b int64) (*http.Response, error) { calls++; return notFound(ctx, a, b) }, Options{})
	if !errors.Is(err, ErrNotFound) || calls != 1 {
		t.Fatalf("not found: err=%v calls=%d", err, calls)
	}
}

func TestSkipExistingAndUnknownHash(t *testing.T) {
	data, sum := testData(5_000)
	s := newServer(t, data)
	dst := filepath.Join(t.TempDir(), "f.bin")
	os.WriteFile(dst, data, 0o644)
	if skipped, err := File(context.Background(), dst, int64(len(data)), sum, s.open(), Options{}); err != nil || !skipped || s.requests.Load() != 0 {
		t.Fatalf("existing file: skipped=%v err=%v requests=%d", skipped, err, s.requests.Load())
	}
	// 来源不提供 sha256（如 HuggingFace 小文件）：只按大小判断
	dst2 := filepath.Join(t.TempDir(), "g.bin")
	if _, err := File(context.Background(), dst2, int64(len(data)), "", s.open(), Options{}); err != nil {
		t.Fatal(err)
	}
	check(t, dst2, data)
}

func TestTransient(t *testing.T) {
	cases := map[error]bool{
		&HTTPError{Status: 503}: true,
		&HTTPError{Status: 429}: true,
		&HTTPError{Status: 403}: false,
		&HTTPError{Status: 404}: false,
		ErrNotFound:             false,
		ErrDigestMismatch:       false,
		io.ErrUnexpectedEOF:     true,
		syscall.ECONNRESET:      true,
		syscall.ENOSPC:          false,
		context.Canceled:        false,
		&net.OpError{Op: "read", Err: errors.New("x")}:  true,
		errors.New("remote error: tls: bad record MAC"): true,
		errors.New("open f: permission denied"):         false,
	}
	for err, want := range cases {
		if got := Transient(err); got != want {
			t.Errorf("Transient(%v) = %v, want %v", err, got, want)
		}
	}
}
