package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/sreyun/docker-registry-mirrors/internal/names"
	"github.com/sreyun/docker-registry-mirrors/internal/progress"
	"github.com/sreyun/docker-registry-mirrors/internal/registry"
)

func runFile(args []string) error {
	f := newFlags("file", "<GitHub Release 下载地址>", "下载已同步的 GitHub Release 文件（用法与直接下载 GitHub 地址一样）")
	output := f.String("o", "", "保存路径（默认原文件名）")
	pos, err := f.parse(args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		f.Usage()
		return flag2help()
	}
	url, repo, tag, filename, err := names.File(pos[0])
	if err != nil {
		return err
	}
	host, ns, err := f.mirrorTarget()
	if err != nil {
		return err
	}
	dst := *output
	if dst == "" {
		dst = filename
	}

	client := registry.New(host)
	full := ns + "/" + repo
	m, _, err := client.GetManifest(full, tag, registry.MediaOCIManifest)
	if errors.Is(err, registry.ErrNotFound) {
		return notSynced(filename, url)
	}
	if err != nil {
		return err
	}
	var layer *registry.Descriptor
	for i := range m.Layers {
		if m.Layers[i].MediaType == "application/octet-stream" {
			layer = &m.Layers[i]
			break
		}
	}
	if layer == nil {
		return errors.New("无法解析文件清单")
	}
	fmt.Fprintf(os.Stderr, "下载 %s（%s）→ %s\n", filename, progress.Human(layer.Size), dst)
	bar := progress.New(layer.Size)
	skipped, err := client.Download(full, *layer, dst, bar.Add)
	bar.Finish()
	if err != nil {
		return err
	}
	if skipped {
		fmt.Fprintf(os.Stderr, "已存在且校验通过：%s\n", dst)
	} else {
		fmt.Fprintf(os.Stderr, "完成：%s（sha256 %s）\n", dst, layer.Digest[7:])
	}
	return nil
}
