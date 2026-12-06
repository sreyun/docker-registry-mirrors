package main

// 私有化同步服务（swr-mirror serve）的客户端：读取镜像仓库地址、提交同步请求、等待结果。

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

type serverConfig struct {
	Mirror  string `json:"mirror"` // [http://]<域名>/<命名空间>，客户端拉取用的地址
	Layout  string `json:"layout"` // 主目标的路径布局
	Version string `json:"version"`
}

type serverJob struct {
	ID     int    `json:"id"`
	Kind   string `json:"kind"`
	Input  string `json:"input"`
	Status string `json:"status"`
	Report string `json:"report"`
	URL    string `json:"url"`
}

// 任务结束时的状态
var jobDone = map[string]bool{"succeeded": true, "failed": true, "canceled": true}

func serverURL() string { return strings.TrimSuffix(strings.TrimSpace(os.Getenv(envServer)), "/") }

func fetchServerConfig() (*serverConfig, error) {
	var c serverConfig
	if err := serverJSON(http.MethodGet, "/api/config", nil, &c); err != nil {
		return nil, err
	}
	if c.Mirror == "" {
		return nil, errors.New("同步服务没有返回镜像仓库地址")
	}
	return &c, nil
}

// serverJSON 调用同步服务的 JSON 接口；出错时优先返回服务给出的 error 字段。
func serverJSON(method, path string, body, out any) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, serverURL()+path, r)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "swr-mirror/"+version)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if t := os.Getenv(envToken); t != "" {
		req.Header.Set("Authorization", "Bearer "+t)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&e)
		if e.Error != "" {
			return errors.New(e.Error)
		}
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(out)
}

// requestViaServer 把同步请求提交到私有化同步服务；wait 时等待全部任务结束并打印结果。
func requestViaServer(inputs []string, wait, multiArch bool) error {
	if os.Getenv(envToken) == "" {
		fmt.Fprintf(os.Stderr, "提示：没有设置 %s，同步服务开启了令牌校验时会被拒绝\n", envToken)
	}
	var resp struct {
		Jobs []serverJob `json:"jobs"`
	}
	body := map[string]any{"input": strings.Join(inputs, "\n"), "multi_arch": multiArch}
	if err := serverJSON(http.MethodPost, "/api/jobs", body, &resp); err != nil {
		return fmt.Errorf("提交同步请求失败：%w", err)
	}
	for _, j := range resp.Jobs {
		fmt.Fprintf(os.Stderr, "已提交任务 #%d：%s\n  查看进度：%s\n", j.ID, strings.ReplaceAll(j.Input, "\n", ", "), j.URL)
	}
	if !wait {
		fmt.Fprintln(os.Stderr, "加 --wait 可等待同步完成并显示结果。")
		return nil
	}
	failed := 0
	for _, j := range resp.Jobs {
		final, err := waitJob(j.ID)
		if err != nil {
			return err
		}
		fmt.Printf("\n===== 任务 #%d：%s =====\n%s\n", final.ID, statusName(final.Status), strings.TrimSpace(final.Report))
		if final.Status != "succeeded" {
			failed++
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d 个任务没有成功", failed)
	}
	return nil
}

func waitJob(id int) (*serverJob, error) {
	last := ""
	errs := 0
	for {
		var j serverJob
		if err := serverJSON(http.MethodGet, fmt.Sprintf("/api/jobs/%d", id), nil, &j); err != nil {
			if errs++; errs > 20 { // 服务重启等短暂中断时继续等待
				return nil, fmt.Errorf("查询任务 #%d 失败：%w", id, err)
			}
		} else {
			errs = 0
			if j.Status != last {
				fmt.Fprintf(os.Stderr, "任务 #%d：%s\n", id, statusName(j.Status))
				last = j.Status
			}
			if jobDone[j.Status] {
				return &j, nil
			}
		}
		time.Sleep(3 * time.Second)
	}
}

func statusName(s string) string {
	if n, ok := map[string]string{"queued": "排队中", "running": "同步中", "succeeded": "成功", "failed": "失败", "canceled": "已取消"}[s]; ok {
		return n
	}
	return s
}
