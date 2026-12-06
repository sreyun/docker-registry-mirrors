package main

// 内部命令 targets：同步脚本通过它使用目标仓库配置（见 internal/targets）。
//
//	swr-mirror targets env                      登录全部目标、准备 Harbor 项目，输出主目标的 shell 变量（eval 使用）
//	swr-mirror targets repo <路径>              主目标中的仓库名（按 TARGET_LAYOUT 压平或保留多级）
//	swr-mirror targets publish <仓库名> <动作>  把主目标中的仓库设为公开（华为云），输出一句说明
//	swr-mirror targets copy <源引用> <路径> <标签或摘要>  复制到主目标以外的目标，每个目标输出一行结果
//	swr-mirror targets list                     列出目标（不含密码）
//	swr-mirror targets flat <路径>              压平后的仓库名

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/sreyun/docker-registry-mirrors/internal/targets"
)

func runTargets(args []string) error {
	if len(args) == 0 {
		return errors.New("用法：swr-mirror targets env|repo|publish|copy|list|flat ...")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Minute)
	defer cancel()
	switch {
	case args[0] == "flat" && len(args) == 2:
		fmt.Println(targets.Flat(args[1]))
		return nil
	case args[0] == "repo" && len(args) == 2:
		if !targets.ValidPath(args[1]) {
			return fmt.Errorf("路径不合法：%q", args[1])
		}
		if os.Getenv("TARGET_LAYOUT") == targets.LayoutFlat {
			fmt.Println(targets.Flat(args[1]))
		} else {
			fmt.Println(args[1])
		}
		return nil
	}

	// 旧配置（只有 REGISTRY / NAMESPACE 等变量）且没有额外目标时，copy 什么也不用做：
	// 不读取配置，避免与本次同步无关的配置问题在每条结果里报出复制失败
	multi := os.Getenv("SYNC_TARGETS_FILE") != "" || strings.TrimSpace(os.Getenv("SYNC_TARGETS")) != ""
	if args[0] == "copy" && !multi && os.Getenv("EXTRA_REGISTRY") == "" {
		return nil
	}
	set, err := targets.Load()
	if err != nil {
		if args[0] == "publish" && len(args) == 3 { // 不能静默失败：结果里要看得到
			fmt.Printf(" · ⚠️ 设为公开失败，%s前可能需要登录", args[2])
		}
		if args[0] == "copy" {
			fmt.Println("⚠️ 目标仓库配置有误，未复制：" + cleanLine(err.Error()))
			return nil
		}
		return err
	}
	ready := os.Getenv("SYNC_TARGETS_READY") == "true" // 私有化同步服务已完成登录与 Harbor 项目准备
	switch {
	case args[0] == "list":
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false)
		return enc.Encode(set.Redact())

	case args[0] == "env":
		p, ok := set.Primary()
		if !ok {
			return errors.New("没有启用的目标仓库")
		}
		if !ready {
			setupTargets(ctx, set.Enabled())
		}
		host, plain := p.ClientRegistry()
		vars := [][2]string{
			{"REGISTRY", p.Registry}, {"NAMESPACE", p.Namespace},
			{"TARGET_TYPE", p.Type}, {"TARGET_LAYOUT", p.Layout},
			{"REGISTRY_PLAIN_HTTP", boolStr(p.PlainHTTP)}, {"REGISTRY_INSECURE", boolStr(p.Insecure)},
		}
		if p.PublicRegistry != "" {
			vars = append(vars, [2]string{"PUBLIC_REGISTRY", host}, [2]string{"PUBLIC_PLAIN_HTTP", boolStr(plain)})
		}
		for _, kv := range vars {
			fmt.Printf("%s=%s\n", kv[0], shellQuote(kv[1]))
		}
		return nil

	case args[0] == "publish" && len(args) == 3:
		p, ok := set.Primary()
		if !ok {
			return nil
		}
		if !targets.ValidPath(args[1]) {
			fmt.Printf(" · ⚠️ 设为公开失败，%s前可能需要登录", args[2])
			return fmt.Errorf("仓库名不合法：%q", args[1])
		}
		note, err := targets.Publish(ctx, p, args[1])
		switch {
		case err != nil:
			fmt.Printf(" · ⚠️ 设为公开失败，%s前可能需要登录", args[2])
			fmt.Fprintln(os.Stderr, "设为公开失败："+err.Error())
		case note != "":
			fmt.Printf(" · 已设为公开，无需登录即可%s", args[2])
		}
		return nil

	case args[0] == "copy" && len(args) == 4:
		extras := set.Extras()
		if len(extras) == 0 {
			return nil
		}
		if !ready {
			setupTargets(ctx, extras)
		}
		var srcFlags []string
		if os.Getenv("REGISTRY_PLAIN_HTTP") == "true" {
			srcFlags = []string{"--from-plain-http"}
		} else if os.Getenv("REGISTRY_INSECURE") == "true" {
			srcFlags = []string{"--from-insecure"}
		}
		var lines []string
		for _, t := range extras {
			dest, err := targets.Copy(ctx, args[1], srcFlags, t, args[2], args[3])
			if err != nil {
				lines = append(lines, fmt.Sprintf("⚠️ %s 复制失败：%s", t.Name, cleanLine(err.Error())))
				continue
			}
			line := fmt.Sprintf("%s：`%s`", t.Name, clientRef(t, dest))
			if note, err := targets.Publish(ctx, t, t.Repo(args[2])); err != nil {
				line += "（设为公开失败）"
			} else if note != "" {
				line += "（" + note + "）"
			}
			lines = append(lines, line)
		}
		fmt.Println(strings.Join(lines, "\n"))
		return nil
	}
	return fmt.Errorf("参数不正确：%v", args)
}

// setupTargets 把各目标的凭据写入 docker 凭据文件，并确认 Harbor 项目存在（失败只警告，复制时会报出具体原因）。
func setupTargets(ctx context.Context, ts []targets.Target) {
	if err := targets.WriteAuth(targets.DockerConfigPath(), ts); err != nil {
		fmt.Fprintln(os.Stderr, "写入仓库凭据失败："+err.Error())
	}
	for _, t := range ts {
		if created, err := targets.EnsureHarborProject(ctx, t); err != nil {
			fmt.Fprintf(os.Stderr, "%s：%v\n", t.Name, err)
		} else if created {
			fmt.Fprintf(os.Stderr, "%s：已创建 Harbor 项目 %s\n", t.Name, t.HarborProject())
		}
	}
}

// clientRef 把推送地址换成客户端地址（目标配置了 PublicRegistry 时）。
func clientRef(t targets.Target, dest string) string {
	host, _ := t.ClientRegistry()
	return host + strings.TrimPrefix(dest, t.Registry)
}

func cleanLine(s string) string {
	s = strings.NewReplacer("`", "", "\n", " ", "\r", "").Replace(s)
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return s
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}
