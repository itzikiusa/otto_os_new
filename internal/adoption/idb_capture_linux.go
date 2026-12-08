//go:build linux

package adoption

import (
	"golang.org/x/sys/unix"
	"os"
	"syscall"
)

func idbCaptureStat(info os.FileInfo) (idbCaptureIdentity, error) {
	s, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return idbCaptureIdentity{}, idbCaptureFailure("native_stat_required")
	}
	return idbCaptureIdentity{Device: uint64(s.Dev), Inode: s.Ino, Size: s.Size, Modified: s.Mtim.Sec*1e9 + s.Mtim.Nsec, Changed: s.Ctim.Sec*1e9 + s.Ctim.Nsec, UID: s.Uid, Mode: info.Mode()}, nil
}
func idbCaptureOpenRead(path string) (*os.File, error) {
	fd, e := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if e != nil {
		return nil, e
	}
	return os.NewFile(uintptr(fd), path), nil
}
func idbCaptureCloneFile(string, string) error {
	return idbCaptureFailure("APFS_clone_backend_unavailable_no_fallback")
}
