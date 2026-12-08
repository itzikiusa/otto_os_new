//go:build darwin || linux

package gomemdiag

import (
	"os"
	"syscall"
)

func fileUID(info os.FileInfo) (uint32, bool) {
	v, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return v.Uid, true
}
func currentUID() (uint32, bool) {
	v := os.Getuid()
	if v < 0 {
		return 0, false
	}
	return uint32(v), true
}
func noFollow() int { return syscall.O_NOFOLLOW | syscall.O_NONBLOCK }
