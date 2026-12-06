package server

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// message 是一条通知：各渠道按自己的格式渲染。
type message struct {
	Event string   `json:"event"`
	Title string   `json:"title"`
	Lines []string `json:"lines"`
	URL   string   `json:"url,omitempty"`
	Job   *Job     `json:"job,omitempty"`
	Sub   string   `json:"subscription,omitempty"`
}

func (m message) text() string {
	s := m.Title + "\n" + strings.Join(m.Lines, "\n")
	if m.URL != "" {
		s += "\n" + m.URL
	}
	return s
}

func (m message) markdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "**%s**\n", m.Title)
	for _, l := range m.Lines {
		fmt.Fprintf(&b, "> %s\n", l)
	}
	if m.URL != "" {
		fmt.Fprintf(&b, "\n[查看详情](%s)", m.URL)
	}
	return b.String()
}

// notifier 异步发送通知；失败重试 3 次，只记日志，不影响任务。
type notifier struct {
	settings *settingsStore
	metrics  *metrics
	http     *http.Client
	now      func() time.Time
}

func newNotifier(st *settingsStore, m *metrics) *notifier {
	return &notifier{settings: st, metrics: m, http: &http.Client{Timeout: 15 * time.Second}, now: time.Now}
}

// emit 把消息发给订阅了该事件的全部渠道。
func (n *notifier) emit(msg message) {
	for _, w := range n.settings.Get().Notify {
		if !w.Wants(msg.Event) {
			continue
		}
		go func(w Webhook) {
			var err error
			for try := 0; try < 3; try++ {
				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				err = n.send(ctx, w, msg)
				cancel()
				if err == nil {
					return
				}
				time.Sleep(time.Duration(try+1) * 5 * time.Second)
			}
			n.metrics.notifyFailed()
			log.Printf("通知「%s」发送失败：%v", w.Name, err)
		}(w)
	}
}

// send 按渠道格式发送一条消息。
func (n *notifier) send(ctx context.Context, w Webhook, msg message) error {
	target := w.URL
	var body any
	hdr := http.Header{"Content-Type": {"application/json"}}
	switch w.Type {
	case "wecom": // 企业微信群机器人
		body = map[string]any{"msgtype": "markdown", "markdown": map[string]string{"content": msg.markdown()}}
	case "dingtalk": // 钉钉群机器人；加签：timestamp + "\n" + secret 的 HMAC-SHA256
		body = map[string]any{"msgtype": "markdown", "markdown": map[string]string{"title": msg.Title, "text": msg.markdown()}}
		if w.Secret != "" {
			ts := strconv.FormatInt(n.now().UnixMilli(), 10)
			mac := hmac.New(sha256.New, []byte(w.Secret))
			mac.Write([]byte(ts + "\n" + w.Secret))
			u, err := url.Parse(target)
			if err != nil {
				return err
			}
			q := u.Query()
			q.Set("timestamp", ts)
			q.Set("sign", base64.StdEncoding.EncodeToString(mac.Sum(nil)))
			u.RawQuery = q.Encode()
			target = u.String()
		}
	case "feishu": // 飞书群机器人；加签：以 timestamp + "\n" + secret 为密钥对空串做 HMAC-SHA256
		m := map[string]any{"msg_type": "text", "content": map[string]string{"text": msg.text()}}
		if w.Secret != "" {
			ts := strconv.FormatInt(n.now().Unix(), 10)
			mac := hmac.New(sha256.New, []byte(ts+"\n"+w.Secret))
			m["timestamp"], m["sign"] = ts, base64.StdEncoding.EncodeToString(mac.Sum(nil))
		}
		body = m
	default: // 通用 Webhook：JSON；配置了密钥时带 X-Swr-Mirror-Signature: sha256=<HMAC(body)>
		body = map[string]any{"event": msg.Event, "title": msg.Title, "lines": msg.Lines, "text": msg.text(),
			"url": msg.URL, "job": msg.Job, "subscription": msg.Sub, "time": n.now().UTC().Format(time.RFC3339)}
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	if w.Type == "webhook" && w.Secret != "" {
		mac := hmac.New(sha256.New, []byte(w.Secret))
		mac.Write(raw)
		hdr.Set("X-Swr-Mirror-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header = hdr
	req.Header.Set("User-Agent", "swr-mirror-server")
	resp, err := n.http.Do(req)
	if err != nil {
		return fmt.Errorf("请求失败：%s", redactURL(err.Error()))
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("HTTP %d：%s", resp.StatusCode, clip(string(b), 200))
	}
	// 机器人接口出错时仍返回 200，错误码在响应里
	var r struct {
		ErrCode *int   `json:"errcode"`
		ErrMsg  string `json:"errmsg"`
		Code    *int   `json:"code"`
		Msg     string `json:"msg"`
	}
	if json.Unmarshal(b, &r) == nil {
		if r.ErrCode != nil && *r.ErrCode != 0 {
			return fmt.Errorf("错误码 %d：%s", *r.ErrCode, r.ErrMsg)
		}
		if r.Code != nil && *r.Code != 0 {
			return fmt.Errorf("错误码 %d：%s", *r.Code, r.Msg)
		}
	}
	return nil
}

// redactURL 去掉错误信息里的查询参数（机器人令牌）。
func redactURL(s string) string {
	if i := strings.Index(s, "?"); i >= 0 {
		end := strings.IndexAny(s[i:], "\" ")
		if end < 0 {
			return s[:i] + "?…"
		}
		return s[:i] + "?…" + s[i+end:]
	}
	return s
}

// jobMessage 生成任务结束（或等待审批）时的通知。
func jobMessage(ev string, j Job) message {
	label := kinds[j.Kind].label
	items := strings.Split(strings.TrimSpace(j.Input), "\n")
	show := items
	if len(show) > 5 {
		show = append(append([]string{}, items[:5]...), fmt.Sprintf("等 %d 项", len(items)))
	}
	m := message{Event: ev, URL: fmt.Sprintf("%s/#/jobs/%d", j.Origin, j.ID), Job: &j}
	ok, fail := 0, 0
	for _, r := range j.Results {
		if r.OK {
			ok++
		} else {
			fail++
		}
	}
	switch ev {
	case EventApproval:
		m.Title = fmt.Sprintf("⏳ 同步等待审批 #%d（%s）", j.ID, label)
	case EventSucceeded:
		m.Title = fmt.Sprintf("✅ 同步成功 #%d（%s）", j.ID, label)
	case EventVuln:
		m.Title = fmt.Sprintf("⚠️ 同步的镜像有漏洞 #%d", j.ID)
	default:
		m.Title = fmt.Sprintf("❌ 同步失败 #%d（%s）", j.ID, label)
		if j.Status == StatusSucceeded {
			m.Title = fmt.Sprintf("⚠️ 同步部分失败 #%d（%s）", j.ID, label)
		}
	}
	if ev == EventVuln {
		for _, r := range j.Results {
			if r.Scan != nil && r.Scan.Warn {
				m.Lines = append(m.Lines, fmt.Sprintf("%s：%s", r.Item, r.Scan.Summary()))
			}
		}
		return m
	}
	m.Lines = append(m.Lines, show...)
	if ok+fail > 0 {
		m.Lines = append(m.Lines, fmt.Sprintf("成功 %d 项，失败 %d 项", ok, fail))
	}
	if j.Requester != "" {
		m.Lines = append(m.Lines, "提交者："+j.Requester)
	}
	return m
}
