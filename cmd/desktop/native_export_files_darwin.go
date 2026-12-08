//go:build darwin

package main

import (
	"errors"
	"golang.org/x/sys/unix"
	"os"
	"path/filepath"
)

func nativeExportCloneFile(source, target string) error {
	fd, e := unix.Open(source, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if e != nil {
		return e
	}
	file := os.NewFile(uintptr(fd), source)
	defer file.Close()
	info, e := file.Stat()
	if e != nil {
		return e
	}
	if !info.Mode().IsRegular() {
		return errors.New("native export regular clone source required")
	}
	directory, e := unix.Open(filepath.Dir(target), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if e != nil {
		return e
	}
	defer unix.Close(directory)
	return unix.Fclonefileat(fd, directory, filepath.Base(target), unix.CLONE_NOFOLLOW)
}
func nativeExportRenameExclusive(source, target string) error {
	return unix.RenamexNp(source, target, unix.RENAME_EXCL)
}
