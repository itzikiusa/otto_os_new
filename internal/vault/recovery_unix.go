//go:build darwin || linux

package vault

import (
	"encoding/json"
	"errors"
	"golang.org/x/sys/unix"
	"io"
	"os"
	"otto/internal/core"
)

func createRecoveryIgnore(root, dir string) bool {
	parent, name, e := textParent(root, dir+"/.gitignore")
	if e != nil {
		return false
	}
	defer closeFD(parent)
	fd, e := unix.Openat(parent, name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0640)
	if errors.Is(e, unix.EEXIST) {
		return true
	}
	if e != nil {
		return false
	}
	f := os.NewFile(uintptr(fd), name)
	defer f.Close()
	_, e = f.WriteString(recoveryGitignore)
	return e == nil
}
func writeLight(root, rel string, raw []byte) error {
	parent, name, e := textParent(root, rel)
	if e != nil {
		return e
	}
	defer closeFD(parent)
	if e = unix.Fchmod(parent, 0700); e != nil {
		return dbError("protect recovery directory", e)
	}
	temp := "." + name + ".otto-tmp-" + core.NewID()
	fd, e := unix.Openat(parent, temp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if e != nil {
		return dbError("create recovery temp", e)
	}
	complete := false
	defer func() {
		if !complete {
			_ = unix.Unlinkat(parent, temp, 0)
		}
	}()
	f := os.NewFile(uintptr(fd), temp)
	if _, e = f.Write(raw); e != nil {
		f.Close()
		return dbError("write recovery record", e)
	}
	// rustix::fs::fsync is deliberately plain fsync here, unlike note fullsync.
	if e = unix.Fsync(fd); e != nil {
		f.Close()
		return dbError("flush recovery record", e)
	}
	_ = f.Close()
	if e = unix.Renameat(parent, temp, parent, name); e != nil {
		return dbError("replace recovery record", e)
	}
	complete = true
	return nil
}
func writeBlob(root, sha string, raw []byte, linkFrom *string) error {
	rel := recoveryBlobs + "/" + sha
	parent, name, e := textParent(root, rel)
	if e != nil {
		return e
	}
	defer closeFD(parent)
	var st unix.Stat_t
	if unix.Fstatat(parent, name, &st, unix.AT_SYMLINK_NOFOLLOW) == nil {
		return nil
	}
	if linkFrom != nil {
		srcParent, srcName, e := textParent(root, *linkFrom)
		if e == nil {
			e = unix.Linkat(srcParent, srcName, parent, name, 0)
			closeFD(srcParent)
			if e == nil {
				return nil
			}
		}
	}
	return writeLight(root, rel, raw)
}
func unlinkRecovery(root, rel string) {
	parent, name, e := textParent(root, rel)
	if e != nil {
		return
	}
	defer closeFD(parent)
	_ = unix.Unlinkat(parent, name, 0)
}
func recoveryReadSync(root, rel string) ([]byte, error) {
	parent, name, e := textParent(root, rel)
	if e != nil {
		return nil, e
	}
	defer closeFD(parent)
	fd, e := unix.Openat(parent, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if errors.Is(e, unix.ENOENT) {
		return nil, nil
	}
	if e != nil {
		return nil, dbError("open recovery record", e)
	}
	f := os.NewFile(uintptr(fd), name)
	defer f.Close()
	raw, e := io.ReadAll(f)
	if e != nil {
		return nil, dbError("read recovery record", e)
	}
	if raw == nil {
		raw = []byte{}
	}
	return raw, nil
}
func appendPathIndex(root string, lines []pathIndexLine) {
	if len(lines) == 0 {
		return
	}
	parent, name, e := textParent(root, ".otto-history/.path-index.jsonl")
	if e != nil {
		return
	}
	defer closeFD(parent)
	fd, e := unix.Openat(parent, name, unix.O_WRONLY|unix.O_APPEND|unix.O_CREAT|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if e != nil {
		return
	}
	f := os.NewFile(uintptr(fd), name)
	defer f.Close()
	buf := []byte{}
	for _, line := range lines {
		if raw, e := json.Marshal(line); e == nil {
			buf = append(buf, raw...)
			buf = append(buf, '\n')
		}
	}
	_, _ = f.Write(buf)
}

func recoveryWrite(root, rel string, raw []byte) error {
	parent, name, err := textParent(root, rel)
	if err != nil {
		return err
	}
	defer closeFD(parent)
	if err = unix.Fchmod(parent, 0700); err != nil {
		return dbError("protect recovery directory", err)
	}
	return atomicReplaceAt(parent, name, raw)
}
func removeRecovery(root, rel string) error {
	parent, name, err := textParent(root, rel)
	if err != nil {
		return err
	}
	defer closeFD(parent)
	return unix.Unlinkat(parent, name, 0)
}
