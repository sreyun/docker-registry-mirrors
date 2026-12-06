//go:build unix

package server

import (
	"os/exec"
	"syscall"
)

// setProcGroup 让同步脚本在独立的进程组中运行，取消时整组结束（包括 skopeo、oras、curl 等子进程）。
func setProcGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
