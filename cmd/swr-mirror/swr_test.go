package main

import "testing"

// syncedRepo 决定清理工具能碰哪些仓库：命名空间里自己推送的业务镜像必须排除在外。
func TestSyncedRepo(t *testing.T) {
	for name, want := range map[string]bool{
		"docker.io/library/nginx":           true,
		"ghcr.io/owner/app":                 true,
		"registry.ollama.ai/library/smollm": true,
		"files/github.com/jqlang/jq":        true,
		"models/huggingface.co/qwen/qwen3":  true,
		"localhost:5000/x/y":                true,
		"opsbuddy":                          false,
		"aiops-agent":                       false,
		"files/secret":                      false,
		"models/private":                    false,
		"team/internal-app":                 false,
		"docker.io":                         false,
	} {
		if got := syncedRepo(name); got != want {
			t.Errorf("syncedRepo(%q) = %v, want %v", name, got, want)
		}
	}
}
