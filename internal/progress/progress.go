// Package progress 在终端上显示多个文件合计的下载进度。
package progress

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// clearLine 用空格覆盖进度行：不依赖 ANSI 控制符，Windows 旧版控制台也能正常显示。
var clearLine = "\r" + strings.Repeat(" ", 70) + "\r"

// Bar 汇总多个并发下载的字节数，定期刷新一行进度。非终端输出时不刷新进度行。
type Bar struct {
	total int64
	done  atomic.Int64
	out   io.Writer
	tty   bool
	start time.Time
	stop  chan struct{}
	wg    sync.WaitGroup
	mu    sync.Mutex
}

// New 创建进度条；total 为预计总字节数（未知时传 0）。
func New(total int64) *Bar {
	b := &Bar{total: total, out: os.Stderr, tty: isTerminal(os.Stderr), start: time.Now(), stop: make(chan struct{})}
	if b.tty {
		b.wg.Add(1)
		go b.loop()
	}
	return b
}

// Add 增加（或在重新下载时减少）已完成的字节数。
func (b *Bar) Add(n int64) { b.done.Add(n) }

// Println 在不打乱进度行的前提下输出一行信息。
func (b *Bar) Println(format string, a ...any) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.tty {
		fmt.Fprint(b.out, clearLine)
	}
	fmt.Fprintf(b.out, format+"\n", a...)
	if b.tty {
		b.render()
	}
}

// Finish 停止刷新并清掉进度行。
func (b *Bar) Finish() {
	if !b.tty {
		return
	}
	close(b.stop)
	b.wg.Wait()
	b.mu.Lock()
	fmt.Fprint(b.out, clearLine)
	b.mu.Unlock()
}

func (b *Bar) loop() {
	defer b.wg.Done()
	t := time.NewTicker(200 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-b.stop:
			return
		case <-t.C:
			b.mu.Lock()
			b.render()
			b.mu.Unlock()
		}
	}
}

func (b *Bar) render() {
	done := b.done.Load()
	speed := int64(float64(done) / time.Since(b.start).Seconds())
	var line string
	if b.total > 0 {
		line = fmt.Sprintf("%5.1f%%  %s / %s  %s/s", float64(done)*100/float64(b.total), Human(done), Human(b.total), Human(speed))
	} else {
		line = fmt.Sprintf("%s  %s/s", Human(done), Human(speed))
	}
	fmt.Fprintf(b.out, "\r  %-60s", line)
}

// Human 把字节数格式化为易读的形式。
func Human(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func isTerminal(f *os.File) bool {
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}
