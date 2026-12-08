//go:build unix

package fsio

import (
	"errors"
	"io"
	"os"

	"golang.org/x/sys/unix"
)

// removeDeletionDirectory follows Rust std's Unix remove_dir_all boundary:
// a root symlink is unlinked, a regular-file root is retained with ENOTDIR,
// and directory children are removed without following symlinks. Descriptor-
// relative recursion also retains that distinction if a root changes type.
func RemoveDirAll(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return deletionPathError(path, unix.Unlinkat(unix.AT_FDCWD, path, 0))
	}
	return deletionPathError(path, removeDeletionDirectoryAt(unix.AT_FDCWD, path, false))
}
func deletionPathError(path string, err error) error {
	if err == nil {
		return nil
	}
	return &os.PathError{Op: "remove_dir_all", Path: path, Err: err}
}
func removeDeletionDirectoryAt(parent int, name string, child bool) error {
	fd, err := unix.Openat(parent, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		if child && (errors.Is(err, unix.ENOTDIR) || errors.Is(err, unix.ELOOP)) {
			return unix.Unlinkat(parent, name, 0)
		}
		return err
	}
	dir := os.NewFile(uintptr(fd), name)
	defer dir.Close()
	for {
		entries, readErr := dir.ReadDir(128)
		for _, entry := range entries {
			if err := removeDeletionDirectoryAt(fd, entry.Name(), true); err != nil && !errors.Is(err, unix.ENOENT) {
				return err
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return readErr
		}
	}
	if err := unix.Unlinkat(parent, name, unix.AT_REMOVEDIR); err != nil && !errors.Is(err, unix.ENOENT) {
		return err
	}
	return nil
}
