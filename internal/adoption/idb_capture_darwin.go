//go:build darwin

package adoption

import (
	"golang.org/x/sys/unix"
	"os"
	"path/filepath"
	"syscall"
)

func idbCaptureStat(info os.FileInfo) (idbCaptureIdentity, error) {
	s, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return idbCaptureIdentity{}, idbCaptureFailure("native_stat_required")
	}
	return idbCaptureIdentity{Device: uint64(s.Dev), Inode: s.Ino, Size: s.Size, Modified: s.Mtimespec.Sec*1e9 + s.Mtimespec.Nsec, Changed: s.Ctimespec.Sec*1e9 + s.Ctimespec.Nsec, UID: s.Uid, Mode: info.Mode()}, nil
}
func idbCaptureOpenRead(path string) (*os.File, error) {
	fd, e := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if e != nil {
		return nil, e
	}
	return os.NewFile(uintptr(fd), path), nil
}
func idbCaptureCloneFile(source, target string) error {
	in, e := idbCaptureOpenRead(source)
	if e != nil {
		return e
	}
	defer in.Close()
	info, e := in.Stat()
	if e != nil {
		return e
	}
	identity, e := idbCaptureStat(info)
	if e != nil {
		return e
	}
	if !info.Mode().IsRegular() || identity.UID != uint32(os.Getuid()) {
		return idbCaptureFailure("clone_source_regular_owned_required")
	}
	directory, e := unix.Open(filepath.Dir(target), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if e != nil {
		return e
	}
	defer unix.Close(directory)
	return unix.Fclonefileat(int(in.Fd()), directory, filepath.Base(target), unix.CLONE_NOFOLLOW)
}
