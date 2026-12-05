package download

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"syscall"
	"time"
)

// MaxAttempts 是单次操作的最多尝试次数（含第一次）。
var MaxAttempts = 6

// Backoff 是第 attempt 次失败后的等待时间：1s、2s、4s…，最长 30s。测试中可替换。
var Backoff = func(attempt int) time.Duration {
	d := time.Second << attempt
	if d > 30*time.Second || d <= 0 {
		d = 30 * time.Second
	}
	return d
}

type permanentError struct{ err error }

func (p permanentError) Error() string { return p.err.Error() }
func (p permanentError) Unwrap() error { return p.err }

// permanent 标记一个不应重试的错误。
func permanent(err error) error { return permanentError{err} }

// Retry 执行 fn，只对临时错误按指数退避重试；429 时优先遵循 Retry-After。
func Retry(ctx context.Context, fn func() error) error {
	var err error
	for attempt := 0; attempt < MaxAttempts; attempt++ {
		if err = fn(); err == nil {
			return nil
		}
		var p permanentError
		if errors.As(err, &p) {
			return p.err
		}
		if !Transient(err) || attempt == MaxAttempts-1 {
			return err
		}
		wait := Backoff(attempt)
		var he *HTTPError
		if errors.As(err, &he) && he.RetryAfter > 0 && he.RetryAfter < 5*time.Minute {
			wait = he.RetryAfter
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
	return err
}

// Transient 判断错误是否值得重试：网络中断、超时、TLS 异常、连接被重置，以及 408/425/429/5xx。
// 不存在、权限不足、校验失败、磁盘错误、用户取消等都不重试。
func Transient(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, ErrNotFound) || errors.Is(err, ErrDigestMismatch) {
		return false
	}
	var he *HTTPError
	if errors.As(err, &he) {
		switch he.Status {
		case http.StatusRequestTimeout, http.StatusTooEarly, http.StatusTooManyRequests,
			http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			return true
		}
		return false
	}
	if errors.Is(err, syscall.ENOSPC) {
		return false
	}
	if errors.Is(err, errStalled) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) || errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.ECONNABORTED) || errors.Is(err, syscall.EPIPE) ||
		errors.Is(err, syscall.ECONNREFUSED) {
		return true
	}
	var ne net.Error
	if errors.As(err, &ne) {
		return true
	}
	var re *tls.RecordHeaderError
	if errors.As(err, &re) {
		return true
	}
	msg := strings.ToLower(err.Error())
	for _, s := range []string{"connection reset", "broken pipe", "timeout", "tls", "eof", "server closed", "http2:", "no such host", "temporary"} {
		if strings.Contains(msg, s) {
			return true
		}
	}
	return false
}
