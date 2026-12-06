//go:build linux || darwin

package server

import "syscall"

// diskSpace 返回 path 所在文件系统的剩余与总空间（字节）。
func diskSpace(path string) (free, total int64) {
	var st syscall.Statfs_t
	if syscall.Statfs(path, &st) != nil {
		return 0, 0
	}
	return int64(st.Bavail) * int64(st.Bsize), int64(st.Blocks) * int64(st.Bsize)
}
