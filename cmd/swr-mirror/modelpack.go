package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/sreyun/docker-registry-mirrors/internal/download"
	"github.com/sreyun/docker-registry-mirrors/internal/hfsource"
	"github.com/sreyun/docker-registry-mirrors/internal/modelpack"
	"github.com/sreyun/docker-registry-mirrors/internal/progress"
)

// runModelpack 是给 HuggingFace 同步工作流用的内部命令（取代原来的 hf_plan.py）。
//
//	swr-mirror modelpack plan <组织/模型> <版本> <最大字节数>
//	    输出（制表符分隔）：commit <sha> / license <许可证> / file <路径> <大小> <sha256 或 ->
//	swr-mirror modelpack build --name <组织/模型> --commit <sha> --source <URL> [--license L]... --layers <layers.tsv> --out <目录>
//	    读取每行「路径 大小 sha256」，写出 <目录>/config.json 与 <目录>/manifest.json（CNCF ModelPack），打印 config 摘要
func runModelpack(args []string) error {
	if len(args) == 0 {
		return errors.New("用法：swr-mirror modelpack plan|build ...")
	}
	switch args[0] {
	case "plan":
		return modelpackPlan(args[1:])
	case "build":
		return modelpackBuild(args[1:])
	}
	return fmt.Errorf("未知子命令：%s", args[0])
}

func modelpackPlan(args []string) error {
	if len(args) != 3 {
		return errors.New("用法：swr-mirror modelpack plan <组织/模型> <版本> <最大字节数>")
	}
	maxBytes, err := strconv.ParseInt(args[2], 10, 64)
	if err != nil {
		return fmt.Errorf("最大字节数不合法：%w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	p, err := hfsource.FromHF(ctx, envOr("HF_ENDPOINT_SYNC", "https://huggingface.co"), os.Getenv("HF_TOKEN"), args[0], args[1])
	switch {
	case errors.Is(err, download.ErrNotFound), errors.Is(err, hfsource.ErrGated) && !strings.Contains(err.Error(), "HF_TOKEN"):
		return errors.New("模型或版本不存在（也可能是私有模型）：请到 huggingface.co 确认名称与分支")
	case err != nil && strings.Contains(err.Error(), "HF_TOKEN"):
		return errors.New("这是需要申请授权的受限（gated）模型，无法匿名下载，不能同步")
	case err != nil:
		return fmt.Errorf("查询 HuggingFace 失败：%w", err)
	}
	var total int64
	for _, f := range p.Files {
		total += f.Size
	}
	if len(p.Files) == 0 {
		return errors.New("模型里没有可同步的文件")
	}
	if total > maxBytes {
		return fmt.Errorf("模型共 %s，超过单次同步上限 %s", progress.Human(total), progress.Human(maxBytes))
	}
	fmt.Printf("commit\t%s\n", p.Commit)
	for _, l := range p.Licenses {
		fmt.Printf("license\t%s\n", tsvField(l))
	}
	for _, f := range p.Files {
		sha := f.SHA256
		if sha == "" {
			sha = "-"
		}
		fmt.Printf("file\t%s\t%d\t%s\n", f.Path, f.Size, sha)
	}
	return nil
}

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

func modelpackBuild(args []string) error {
	f := flag.NewFlagSet("modelpack build", flag.ContinueOnError)
	name := f.String("name", "", "组织/模型")
	commit := f.String("commit", "", "完整提交 sha")
	source := f.String("source", "", "来源地址")
	layersFile := f.String("layers", "", "每行：路径\\t大小\\tsha256")
	out := f.String("out", "", "输出目录")
	var licenses multiFlag
	f.Var(&licenses, "license", "许可证（可重复）")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *name == "" || *commit == "" || *layersFile == "" || *out == "" {
		return errors.New("--name、--commit、--layers、--out 都是必填项")
	}
	fh, err := os.Open(*layersFile)
	if err != nil {
		return err
	}
	defer fh.Close()
	var files []modelpack.File
	sc := bufio.NewScanner(fh)
	for sc.Scan() {
		parts := strings.Split(sc.Text(), "\t")
		if len(parts) != 3 {
			continue
		}
		size, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil || len(parts[2]) != 64 {
			return fmt.Errorf("layers 文件格式错误：%q", sc.Text())
		}
		files = append(files, modelpack.File{Path: parts[0], Size: size, SHA256: parts[2]})
	}
	if err := sc.Err(); err != nil {
		return err
	}
	cfg, man, err := modelpack.Build(modelpack.Info{Name: *name, Revision: *commit, Source: *source, Licenses: licenses, Created: time.Now()}, files)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(*out, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(*out, "config.json"), cfg, 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(*out, "manifest.json"), man, 0o644); err != nil {
		return err
	}
	fmt.Println(sha256Hex(cfg))
	return nil
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
