package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/sreyun/docker-registry-mirrors/internal/huaweicloud"
	"github.com/sreyun/docker-registry-mirrors/internal/progress"
)

// runSWR 是给同步工作流用的内部命令：直接调用华为云 SWR 管理接口（取代 hcloud）。
// 读取环境变量 HW_AK / HW_SK（或 AK / SK）、REGISTRY、NAMESPACE。
//
//	swr-mirror swr set-public <仓库>
//	swr-mirror swr list-repos              → JSON 数组
//	swr-mirror swr list-tags <仓库>        → JSON 数组
//	swr-mirror swr delete-tag <仓库> <标签>
func runSWR(args []string) error {
	if len(args) == 0 {
		return errors.New("用法：swr-mirror swr set-public|list-repos|list-tags|delete-tag ...")
	}
	ak, sk := firstEnv("HW_AK", "AK"), firstEnv("HW_SK", "SK")
	registry, namespace := os.Getenv("REGISTRY"), os.Getenv("NAMESPACE")
	if namespace == "" {
		return errors.New("缺少环境变量 NAMESPACE")
	}
	c, err := huaweicloud.New(ak, sk, registry)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)

	switch {
	case args[0] == "set-public" && len(args) == 2:
		return c.SetPublic(ctx, namespace, args[1])
	case args[0] == "list-repos" && len(args) == 1:
		repos, err := c.ListRepos(ctx, namespace)
		if err != nil {
			return err
		}
		return enc.Encode(repos)
	case args[0] == "list-tags" && len(args) == 2:
		tags, err := c.ListTags(ctx, namespace, args[1])
		if err != nil {
			return err
		}
		return enc.Encode(tags)
	case args[0] == "delete-tag" && len(args) == 3:
		return c.DeleteTag(ctx, namespace, args[1], args[2])
	case args[0] == "cleanup":
		return swrCleanup(ctx, c, namespace, args[1:])
	}
	return fmt.Errorf("参数不正确：%v", args)
}

// swrCleanup 输出命名空间的存储占用报告，并列出（--apply 时删除）长期未更新的同步标签。
// 只处理同步来的仓库（<域名>/…、files/<域名>/…、models/<域名>/…），绝不触碰命名空间里的其他镜像。
func swrCleanup(ctx context.Context, c *huaweicloud.Client, namespace string, args []string) error {
	f := flag.NewFlagSet("cleanup", flag.ContinueOnError)
	days := f.Int("days", 180, "超过多少天未更新的标签算作过期")
	apply := f.Bool("apply", false, "实际删除过期标签（默认只生成报告）")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *days < 30 {
		return errors.New("--days 不能小于 30，避免误删近期同步的内容")
	}
	repos, err := c.ListRepos(ctx, namespace)
	if err != nil {
		return err
	}
	cutoff := time.Now().AddDate(0, 0, -*days)
	var total, synced, stale int64
	var nSynced, nStale, deleted int
	var rows []string
	for _, r := range repos {
		total += r.Size
		name := strings.ReplaceAll(r.Name, "$", "/")
		if !syncedRepo(name) {
			continue
		}
		nSynced++
		synced += r.Size
		tags, err := c.ListTags(ctx, namespace, name)
		if err != nil {
			return fmt.Errorf("%s：%w", name, err)
		}
		for _, t := range tags {
			updated, err := time.Parse(time.RFC3339, t.Updated)
			if err != nil || updated.After(cutoff) {
				continue
			}
			nStale++
			stale += t.Size
			action := "待清理"
			if *apply {
				if err := c.DeleteTag(ctx, namespace, name, t.Tag); err != nil {
					action = "删除失败：" + err.Error()
				} else {
					action, deleted = "已删除", deleted+1
				}
			}
			rows = append(rows, fmt.Sprintf("| `%s:%s` | %s | %s | %s |", name, t.Tag, progress.Human(t.Size), updated.Format("2006-01-02"), action))
		}
	}
	fmt.Printf("## SWR 存储占用（命名空间 %s）\n\n", namespace)
	fmt.Printf("- 全部仓库：%d 个，%s\n- 同步来的仓库：%d 个，%s\n", len(repos), progress.Human(total), nSynced, progress.Human(synced))
	fmt.Printf("- 超过 %d 天未更新的同步标签：%d 个，约 %s", *days, nStale, progress.Human(stale))
	if *apply {
		fmt.Printf("，已删除 %d 个", deleted)
	}
	fmt.Print("\n\n> 大小按 SWR 统计，同一仓库内共享的层可能被重复计算。只处理同步来的仓库，命名空间里的其他镜像不会被列出或删除。\n\n")
	if len(rows) > 0 {
		fmt.Println("| 标签 | 大小 | 最后更新 | 状态 |")
		fmt.Println("|---|---|---|---|")
		for _, r := range rows {
			fmt.Println(r)
		}
	}
	return nil
}

// syncedRepo 判断仓库是否由同步工作流创建（与 build-index.py 的收录规则一致）。
func syncedRepo(name string) bool {
	rest := name
	for _, p := range []string{"files/", "models/"} {
		rest = strings.TrimPrefix(rest, p)
	}
	host, path, ok := strings.Cut(rest, "/")
	return ok && path != "" && (strings.Contains(host, ".") || strings.Contains(host, ":"))
}

func firstEnv(keys ...string) string {
	for _, k := range keys {
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	return ""
}
