//go:build !unix

package server

import "os/exec"

// setProcGroup：非 Unix 平台只结束脚本进程本身（同步服务通常运行在 Linux 容器中）。
func setProcGroup(cmd *exec.Cmd) {}
