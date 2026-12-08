//go:build darwin || linux

package telemetrycollector

import (
	"errors"
	"golang.org/x/sys/unix"
	"os"
	"path/filepath"
)

func acquireOwnerLock(dir string) (*os.File, error) {
	fd, err := unix.Open(filepath.Join(dir, "collector-owner.lock"), unix.O_CREAT|unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), "collector-owner.lock")
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		file.Close()
		return nil, errors.New("collector ownership lock is not a regular file")
	}
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		file.Close()
		return nil, errors.New("managed collector belongs to a live owner; refusing duplicate startup")
	}
	return file, nil
}

// O_NOFOLLOW rejects an unexpected link before truncation or append.
func openOwnedFile(path string, flags int, mode os.FileMode) (*os.File, error) {
	fd, err := unix.Open(path, flags|unix.O_NOFOLLOW|unix.O_CLOEXEC, uint32(mode.Perm()))
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), path)
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		file.Close()
		return nil, errors.New("managed collector file is not regular")
	}
	return file, nil
}
