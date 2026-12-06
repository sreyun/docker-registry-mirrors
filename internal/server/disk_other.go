//go:build !linux && !darwin

package server

func diskSpace(string) (free, total int64) { return 0, 0 }
