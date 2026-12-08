//go:build darwin || linux

package vault

import (
	"context"
	"errors"
	"golang.org/x/sys/unix"
	"io"
	"os"
	"otto/internal/core"
	"strings"
)

func textParent(root, rel string) (int, string, error) {
	fd, err := unix.Open(root, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, "", core.Error{Kind: core.Conflict, Detail: "open vault root: " + err.Error()}
	}
	parts := strings.Split(rel, "/")
	for i, part := range parts {
		if i == len(parts)-1 {
			return fd, part, nil
		}
		flags := unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC
		next, err := unix.Openat(fd, part, flags, 0)
		if errors.Is(err, unix.ENOENT) {
			if err = unix.Mkdirat(fd, part, 0755); err != nil && !errors.Is(err, unix.EEXIST) {
				unix.Close(fd)
				return -1, "", dbError("create text artifact directory "+part, err)
			}
			next, err = unix.Openat(fd, part, flags, 0)
		}
		if err != nil {
			unix.Close(fd)
			if errors.Is(err, unix.ELOOP) || errors.Is(err, unix.ENOTDIR) {
				return -1, "", core.Error{Kind: core.Forbidden, Detail: "path escapes the vault"}
			}
			return -1, "", dbError("open text artifact directory "+part, err)
		}
		unix.Close(fd)
		fd = next
	}
	unix.Close(fd)
	return -1, "", core.Error{Kind: core.Invalid, Detail: "invalid path: " + rel}
}
func closeFD(fd int) { _ = unix.Close(fd) }
func textFileBytes(ctx context.Context, fd int, name string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var st unix.Stat_t
	err := unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW)
	if err == nil && st.Mode&unix.S_IFMT == unix.S_IFLNK {
		return nil, core.Error{Kind: core.Forbidden, Detail: "text artifact target must not be a symlink"}
	}
	if errors.Is(err, unix.ENOENT) {
		return nil, nil
	}
	if err != nil {
		return nil, dbError("inspect text artifact "+name, err)
	}
	child, err := unix.Openat(fd, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) {
		return nil, nil
	}
	if errors.Is(err, unix.ELOOP) {
		return nil, core.Error{Kind: core.Forbidden, Detail: "text artifact target must not be a symlink"}
	}
	if err != nil {
		return nil, dbError("open text artifact "+name, err)
	}
	file := os.NewFile(uintptr(child), name)
	defer file.Close()
	raw, err := io.ReadAll(file)
	if err != nil {
		return nil, dbError("read text artifact "+name, err)
	}
	if raw == nil {
		raw = []byte{}
	}
	return raw, nil
}
func atomicReplaceAt(parent int, name string, raw []byte) error {
	temp := "." + name + ".otto-tmp-" + core.NewID()
	mode := uint32(0600)
	var st unix.Stat_t
	if unix.Fstatat(parent, name, &st, unix.AT_SYMLINK_NOFOLLOW) == nil {
		mode = uint32(st.Mode) & 0777
	}
	fd, err := unix.Openat(parent, temp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, mode)
	if err != nil {
		return dbError("create text artifact temp "+temp, err)
	}
	complete := false
	defer func() {
		if !complete {
			_ = unix.Unlinkat(parent, temp, 0)
		}
	}()
	file := os.NewFile(uintptr(fd), temp)
	_, err = file.Write(raw)
	if err != nil {
		file.Close()
		return dbError("write text artifact temp "+temp, err)
	}
	if err = syncNoteFile(fd); err != nil {
		file.Close()
		return dbError("flush text artifact temp "+temp, err)
	}
	if err = file.Close(); err != nil {
		return dbError("flush text artifact temp "+temp, err)
	}
	if err = unix.Renameat(parent, temp, parent, name); err != nil {
		return dbError("replace text artifact "+name, err)
	}
	if err = unix.Fsync(parent); err != nil {
		return dbError("flush text artifact directory", err)
	}
	complete = true
	return nil
}
