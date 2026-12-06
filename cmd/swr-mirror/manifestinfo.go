package main

// 内部命令 manifest-info：输出镜像的架构列表与大小（压缩后），供同步结果回复使用（原 manifest_info.py）。
//
//	swr-mirror manifest-info <镜像引用> <源清单文件> <all|system>
//	第 1 行：架构，如 linux/amd64, linux/arm64
//	第 2 行：大小（多架构镜像按 linux/amd64 计算）
//	第 3 行：同一大小的字节数（取不到时为 0），用于同步策略的大小上限与统计
//
// 子清单与镜像配置通过 skopeo 读取，与同步使用同一套代理、镜像源与认证配置。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/sreyun/docker-registry-mirrors/internal/progress"
)

type infoManifest struct {
	MediaType string `json:"mediaType"`
	Config    struct {
		Size int64 `json:"size"`
	} `json:"config"`
	Layers []struct {
		Size int64 `json:"size"`
	} `json:"layers"`
	Manifests []struct {
		Digest   string `json:"digest"`
		Platform *struct {
			OS           string `json:"os"`
			Architecture string `json:"architecture"`
			Variant      string `json:"variant"`
		} `json:"platform"`
	} `json:"manifests"`
}

func (m *infoManifest) size() int64 {
	n := m.Config.Size
	for _, l := range m.Layers {
		n += l.Size
	}
	return n
}

func runManifestInfo(args []string) error {
	if len(args) != 3 {
		return errors.New("用法：swr-mirror manifest-info <镜像引用> <源清单文件> <all|system>")
	}
	ref, path, mode := args[0], args[1], args[2]
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var m infoManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return fmt.Errorf("解析清单失败：%w", err)
	}
	archs, size, n := manifestInfo(ref, &m, mode, skopeoRaw)
	fmt.Println(archs)
	fmt.Println(size)
	fmt.Println(n)
	return nil
}

// manifestInfo 计算架构与大小；fetch 读取子清单或镜像配置（取不到时只影响展示）。
func manifestInfo(ref string, m *infoManifest, mode string, fetch func(args ...string) ([]byte, error)) (archs, size string, bytes int64) {
	if len(m.Manifests) > 0 {
		var plats []string
		pick := ""
		for _, d := range m.Manifests {
			p := d.Platform
			if p == nil || p.OS == "" || p.OS == "unknown" { // 构建证明（attestation）等非镜像条目
				continue
			}
			name := p.OS + "/" + p.Architecture
			if p.Variant != "" {
				name += "/" + p.Variant
			}
			plats = append(plats, name)
			if pick == "" || name == "linux/amd64" {
				pick = d.Digest
			}
		}
		archs = strings.Join(plats, ", ")
		if mode != "all" {
			archs = "linux/amd64"
		}
		if archs == "" {
			archs = "未知"
		}
		size = "未知"
		if pick != "" {
			if raw, err := fetch("--raw", "docker://"+repoOf(ref)+"@"+pick); err == nil {
				var sub infoManifest
				if json.Unmarshal(raw, &sub) == nil {
					bytes = sub.size()
					size = progress.Human(bytes)
				}
			}
		}
		return archs, size, bytes
	}
	archs = "未知"
	if raw, err := fetch("--config", "docker://"+ref); err == nil {
		var cfg struct {
			OS           string `json:"os"`
			Architecture string `json:"architecture"`
		}
		if json.Unmarshal(raw, &cfg) == nil && cfg.Architecture != "" {
			if cfg.OS == "" {
				cfg.OS = "linux"
			}
			archs = cfg.OS + "/" + cfg.Architecture
		}
	}
	return archs, progress.Human(m.size()), m.size()
}

func repoOf(ref string) string {
	if i := strings.Index(ref, "@sha256:"); i >= 0 {
		return ref[:i]
	}
	if i := strings.LastIndex(ref, ":"); i > strings.LastIndex(ref, "/") {
		return ref[:i]
	}
	return ref
}

func skopeoRaw(args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	var global []string
	// 同步服务生成的 registries.conf（Docker Hub 镜像源等）：部分发行版的 skopeo 不读取这个环境变量
	if conf := os.Getenv("CONTAINERS_REGISTRIES_CONF"); conf != "" {
		if _, err := os.Stat(conf); err == nil {
			global = []string{"--registries-conf", conf}
		}
	}
	args = append(append(global, "inspect", "--retry-times", "2"), args...)
	return exec.CommandContext(ctx, "skopeo", args...).Output()
}
