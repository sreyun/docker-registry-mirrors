package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/sreyun/docker-registry-mirrors/internal/names"
	"github.com/sreyun/docker-registry-mirrors/internal/registry"
)

func runImage(args []string) error {
	f := newFlags("image", "<镜像>...", "拉取已同步的容器镜像，并改回原来的名字（默认自动选择 docker / podman / nerdctl）")
	engine := f.String("engine", "", "容器引擎：docker、podman 或 nerdctl（默认自动检测）")
	noTag := f.Bool("no-tag", false, "拉取后不改回原名")
	printOnly := f.Bool("print", false, "只打印国内地址，不拉取")
	pos, err := f.parse(args)
	if err != nil {
		return err
	}
	if len(pos) == 0 {
		f.Usage()
		return flag2help()
	}
	host, ns, err := f.mirrorTarget()
	if err != nil {
		return err
	}
	// 先校验全部名称，再检测容器引擎，输入有误时给出更准确的提示
	refs := make([]string, len(pos))
	for i, in := range pos {
		ref, err := names.Image(in)
		if err != nil {
			return err
		}
		if strings.HasPrefix(ref, names.OllamaHost+"/") {
			return fmt.Errorf("%s 是 Ollama 模型，请用：swr-mirror ollama %s", in, strings.TrimPrefix(strings.TrimPrefix(ref, names.OllamaHost+"/"), "library/"))
		}
		refs[i] = ref
	}
	bin := *engine
	if !*printOnly && bin == "" {
		for _, c := range []string{"docker", "podman", "nerdctl"} {
			if _, err := exec.LookPath(c); err == nil {
				bin = c
				break
			}
		}
		if bin == "" {
			return errors.New("没有找到 docker / podman / nerdctl。可以用 --print 只获取国内地址")
		}
	}

	client := f.client(host)
	var failed []string
	for i, ref := range refs {
		in := pos[i]
		repo, tag := names.SplitRef(ref)
		sep := ":"
		if strings.Contains(ref, "@") {
			sep = "@"
		}
		target := host + "/" + f.repo(ns, repo) + sep + tag
		if *printOnly {
			fmt.Println(target)
			continue
		}
		if _, _, err := client.FetchManifest(f.repo(ns, repo), tag); err != nil {
			if errors.Is(err, registry.ErrNotFound) {
				fmt.Fprintln(os.Stderr, "错误："+notSynced(ref, ref).Error())
				failed = append(failed, in)
				continue
			}
			return err
		}
		fmt.Fprintf(os.Stderr, "==> %s pull %s\n", bin, target)
		if err := run(bin, "pull", target); err != nil {
			failed = append(failed, in)
			continue
		}
		if !*noTag && !strings.Contains(ref, "@") {
			if err := run(bin, "tag", target, ref); err != nil {
				failed = append(failed, in)
				continue
			}
			fmt.Fprintf(os.Stderr, "已改回原名：%s\n", ref)
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("%d 个镜像没有拉取成功：%s", len(failed), strings.Join(failed, " "))
	}
	return nil
}

func run(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Stdout, cmd.Stderr, cmd.Stdin = os.Stdout, os.Stderr, os.Stdin
	return cmd.Run()
}
