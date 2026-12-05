// Package download 是通用的文件下载器：断点续传、大文件分段并行、sha256 校验，
// 只对临时网络错误按指数退避重试（参考了 sreyun/dlmodel 的下载器设计）。
//
// 数据来源由调用方以 OpenFunc 提供，每次重试、每个分段都会重新调用它，
// 因此会跳转到短时效预签名地址的仓库（如华为云 SWR 的 blob）也能正确续传。
package download

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// OpenFunc 请求 [start, end] 字节范围（end < 0 表示到文件末尾；start == 0 且 end < 0 时请求整个文件）。
// 返回 200 或 206 的响应；不存在时返回 ErrNotFound，其他 HTTP 错误返回 *HTTPError。
type OpenFunc func(ctx context.Context, start, end int64) (*http.Response, error)

// ErrNotFound 表示数据源里没有该文件。
var ErrNotFound = errors.New("not found")

// ErrDigestMismatch 表示下载完成后 sha256 不符。
var ErrDigestMismatch = errors.New("sha256 校验失败")

// HTTPError 是非 2xx 的 HTTP 响应。
type HTTPError struct {
	Status     int
	URL        string
	RetryAfter time.Duration
}

func (e *HTTPError) Error() string { return fmt.Sprintf("%s：HTTP %d", e.URL, e.Status) }

// NewHTTPError 由响应构造错误（读取 Retry-After）。
func NewHTTPError(resp *http.Response) *HTTPError {
	e := &HTTPError{Status: resp.StatusCode, URL: resp.Request.URL.Redacted()}
	if s := resp.Header.Get("Retry-After"); s != "" {
		if sec, err := time.ParseDuration(s + "s"); err == nil {
			e.RetryAfter = sec
		}
	}
	if i := strings.Index(e.URL, "?"); i >= 0 { // 预签名地址的查询参数里有签名，不要打印
		e.URL = e.URL[:i]
	}
	return e
}

// Options 控制下载方式。
type Options struct {
	Conns       int         // 单个大文件的并行连接数（默认 4）
	ChunkSize   int64       // 分段大小（默认 32 MiB）
	MinParallel int64       // 不小于该大小才分段（默认 64 MiB）
	OnBytes     func(int64) // 进度回调，可为负（重新下载时回退）
	OnStatus    func(string)
	// IdleTimeout：连接在这么久内收不到任何数据就断开重连（默认 60 秒）。
	// 跨境连接可能停住却不断开，没有这个超时会一直挂着。
	IdleTimeout time.Duration
}

func (o *Options) defaults() {
	if o.Conns <= 0 {
		o.Conns = 4
	}
	if o.IdleTimeout <= 0 {
		o.IdleTimeout = 60 * time.Second
	}
	if o.ChunkSize <= 0 {
		o.ChunkSize = 32 << 20
	}
	if o.MinParallel <= 0 {
		o.MinParallel = 64 << 20
	}
}

func (o *Options) add(n int64) {
	if o.OnBytes != nil && n != 0 {
		o.OnBytes(n)
	}
}

// File 下载到 dst：先写 dst.partial，完成并校验后改名。dst 已存在且大小、sha256 均符合时直接跳过。
// size 为 0 表示未知（只能单连接下载）；sha256Hex 为空时只校验大小。
func File(ctx context.Context, dst string, size int64, sha256Hex string, open OpenFunc, opt Options) (skipped bool, err error) {
	opt.defaults()
	sha256Hex = strings.ToLower(strings.TrimPrefix(sha256Hex, "sha256:"))
	if done, err := alreadyDone(dst, size, sha256Hex); err == nil && done {
		if st, err := os.Stat(dst); err == nil {
			opt.add(st.Size())
		}
		return true, nil
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return false, err
	}
	part := dst + ".partial"
	if size >= opt.MinParallel && opt.Conns > 1 {
		err = parallel(ctx, part, size, sha256Hex, open, opt)
		if errors.Is(err, errNoRange) { // 服务端不支持 Range：改为单连接
			_ = os.Remove(part)
			_ = os.Remove(part + ".chunks")
			err = single(ctx, part, size, sha256Hex, open, opt)
		}
	} else {
		_ = os.Remove(part + ".chunks") // 以前分段下载留下的记录不再适用
		err = single(ctx, part, size, sha256Hex, open, opt)
	}
	if err != nil {
		return false, err
	}
	if err := os.Rename(part, dst); err != nil {
		_ = os.Remove(dst) // Windows 上目标已存在时 Rename 会失败
		if err := os.Rename(part, dst); err != nil {
			return false, err
		}
	}
	return false, nil
}

func alreadyDone(dst string, size int64, want string) (bool, error) {
	st, err := os.Stat(dst)
	if err != nil || !st.Mode().IsRegular() || (size > 0 && st.Size() != size) {
		return false, err
	}
	if want == "" {
		return size > 0, nil
	}
	got, err := fileSHA256(dst)
	return err == nil && got == want, err
}

// single 单连接下载：追加写入并增量计算 sha256，失败后从已下载的位置续传。
func single(ctx context.Context, part string, size int64, want string, open OpenFunc, opt Options) error {
	f, err := os.OpenFile(part, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	have, err := io.Copy(h, f) // 续传：已下载部分计入哈希（每次运行只读一遍）
	if err != nil {
		return err
	}
	if size > 0 && have > size {
		if err := resetFile(f, h); err != nil {
			return err
		}
		have = 0
	}
	opt.add(have)

	err = Retry(ctx, func() error {
		if size > 0 && have == size {
			return nil
		}
		resp, wd, err := openWatched(ctx, open, have, -1, opt.IdleTimeout)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		defer wd.stop()
		if have > 0 && resp.StatusCode != http.StatusPartialContent { // 不支持 Range：从头开始
			opt.add(-have)
			if err := resetFile(f, h); err != nil {
				return permanent(err)
			}
			have = 0
		}
		n, err := io.Copy(io.MultiWriter(f, h), countingReader(wd, &opt))
		have += n
		if err != nil {
			return err // 读到一半断开：属于临时错误，下次从 have 续传
		}
		if size > 0 && have < size {
			return io.ErrUnexpectedEOF
		}
		return nil
	})
	if err != nil {
		return err
	}
	if size > 0 && have != size {
		return fmt.Errorf("大小不符：期望 %d，实际 %d", size, have)
	}
	if want != "" && hex.EncodeToString(h.Sum(nil)) != want {
		f.Close()
		_ = os.Remove(part)
		return fmt.Errorf("%w：%s", ErrDigestMismatch, filepath.Base(strings.TrimSuffix(part, ".partial")))
	}
	return nil
}

func resetFile(f *os.File, h hash.Hash) error {
	h.Reset()
	if err := f.Truncate(0); err != nil {
		return err
	}
	_, err := f.Seek(0, io.SeekStart)
	return err
}

var errNoRange = errors.New("服务端不支持分段下载")

// chunkState 记录分段下载进度，保存在 dst.partial.chunks，用于中断后续传。
type chunkState struct {
	Size  int64  `json:"size"`
	Chunk int64  `json:"chunk"`
	Done  []bool `json:"done"`
}

// parallel 分段并行下载：预分配文件，多个连接各自写入自己的区间，完成后整体校验 sha256。
func parallel(ctx context.Context, part string, size int64, want string, open OpenFunc, opt Options) error {
	n := int((size + opt.ChunkSize - 1) / opt.ChunkSize)
	state := &chunkState{Size: size, Chunk: opt.ChunkSize, Done: make([]bool, n)}
	sidecar := part + ".chunks"
	if b, err := os.ReadFile(sidecar); err == nil {
		var s chunkState
		if json.Unmarshal(b, &s) == nil && s.Size == size && s.Chunk == opt.ChunkSize && len(s.Done) == n {
			state = &s
		}
	} else if st, err := os.Stat(part); err == nil && st.Size() <= size {
		// 以前是单连接下载：顺序写入的前缀有效
		for i := 0; int64(i+1)*opt.ChunkSize <= st.Size(); i++ {
			state.Done[i] = true
		}
	}

	f, err := os.OpenFile(part, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := f.Truncate(size); err != nil {
		return err
	}

	var todo []int
	for i, d := range state.Done {
		if d {
			opt.add(chunkLen(i, size, opt.ChunkSize))
		} else {
			todo = append(todo, i)
		}
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		mu       sync.Mutex
		firstErr error
		wg       sync.WaitGroup
		work     = make(chan int)
	)
	save := func(i int) {
		mu.Lock()
		defer mu.Unlock()
		state.Done[i] = true
		if b, err := json.Marshal(state); err == nil {
			_ = os.WriteFile(sidecar, b, 0o644)
		}
	}
	fail := func(err error) {
		mu.Lock()
		if firstErr == nil {
			firstErr = err
			cancel()
		}
		mu.Unlock()
	}
	for w := 0; w < opt.Conns; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range work {
				if err := fetchChunk(ctx, f, i, size, open, &opt); err != nil {
					fail(err)
					continue
				}
				save(i)
			}
		}()
	}
	for _, i := range todo {
		if ctx.Err() != nil {
			break
		}
		work <- i
	}
	close(work)
	wg.Wait()
	if firstErr != nil {
		return firstErr
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if want != "" {
		if opt.OnStatus != nil {
			opt.OnStatus("校验 " + filepath.Base(strings.TrimSuffix(part, ".partial")))
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return err
		}
		h := sha256.New()
		if _, err := io.Copy(h, f); err != nil {
			return err
		}
		if hex.EncodeToString(h.Sum(nil)) != want {
			f.Close()
			_ = os.Remove(part)
			_ = os.Remove(sidecar)
			return fmt.Errorf("%w：%s", ErrDigestMismatch, filepath.Base(strings.TrimSuffix(part, ".partial")))
		}
	}
	_ = os.Remove(sidecar)
	return nil
}

func chunkLen(i int, size, chunk int64) int64 {
	start := int64(i) * chunk
	if start+chunk > size {
		return size - start
	}
	return chunk
}

// fetchChunk 下载第 i 段；中途断开时从已写入的位置续传。
func fetchChunk(ctx context.Context, f *os.File, i int, size int64, open OpenFunc, opt *Options) error {
	start := int64(i) * opt.ChunkSize
	end := start + chunkLen(i, size, opt.ChunkSize) - 1
	var written int64
	err := Retry(ctx, func() error {
		resp, wd, err := openWatched(ctx, open, start+written, end, opt.IdleTimeout)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		defer wd.stop()
		if resp.StatusCode != http.StatusPartialContent {
			return permanent(errNoRange)
		}
		w := &offsetWriter{f: f, off: start + written}
		n, err := io.Copy(w, io.LimitReader(countingReader(wd, opt), end-start-written+1))
		written += n
		if err != nil {
			return err
		}
		if start+written <= end {
			return io.ErrUnexpectedEOF
		}
		return nil
	})
	if err != nil {
		opt.add(-written) // 这一段下次会重新下载
	}
	return err
}

// errStalled 表示连接长时间收不到数据，被主动断开（属于临时错误，会续传重试）。
var errStalled = errors.New("连接长时间没有数据，已断开重连")

// watchdog 在 idle 时间内没有读到任何数据时取消请求，防止停住但不断开的连接一直挂着。
type watchdog struct {
	r      io.Reader
	idle   time.Duration
	timer  *time.Timer
	cancel context.CancelFunc
	fired  atomic.Bool
}

// openWatched 发起请求并为响应体加上空闲超时（从发起请求起就开始计时）。
func openWatched(ctx context.Context, open OpenFunc, start, end int64, idle time.Duration) (*http.Response, *watchdog, error) {
	actx, cancel := context.WithCancel(ctx)
	wd := &watchdog{idle: idle, cancel: cancel}
	wd.timer = time.AfterFunc(idle, func() { wd.fired.Store(true); cancel() })
	resp, err := open(actx, start, end)
	if err != nil {
		wd.stop()
		if wd.fired.Load() && ctx.Err() == nil {
			return nil, nil, errStalled
		}
		return nil, nil, err
	}
	wd.r = resp.Body
	return resp, wd, nil
}

func (w *watchdog) Read(p []byte) (int, error) {
	n, err := w.r.Read(p)
	if n > 0 {
		w.timer.Reset(w.idle)
	}
	if err != nil && err != io.EOF && w.fired.Load() {
		return n, errStalled
	}
	return n, err
}

func (w *watchdog) stop() {
	w.timer.Stop()
	w.cancel()
}

type offsetWriter struct {
	f   *os.File
	off int64
}

func (w *offsetWriter) Write(p []byte) (int, error) {
	n, err := w.f.WriteAt(p, w.off)
	w.off += int64(n)
	return n, err
}

type progressReader struct {
	r   io.Reader
	opt *Options
}

func (p progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.opt.add(int64(n))
	return n, err
}

func countingReader(r io.Reader, opt *Options) io.Reader { return progressReader{r, opt} }

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
