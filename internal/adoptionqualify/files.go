// Package adoptionqualify assesses host-selected inactive copies. It never
// starts a daemon or promotes historical metadata to final live ownership.
package adoptionqualify

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"otto/internal/adoption"
	"path/filepath"
	"regexp"
	"syscall"
)

var errQualification = errors.New("inactive copy qualification failed; source unchanged")
var shaPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)
var sum384Pattern = regexp.MustCompile(`^[a-f0-9]{96}$`)
var migrationPattern = regexp.MustCompile(`^([0-9]{4})_([a-z0-9_]+)\.sql$`)

func sha(raw []byte) string { h := sha256.Sum256(raw); return hex.EncodeToString(h[:]) }
func canonical(path string) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return errQualification
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || resolved != path {
		return errQualification
	}
	return nil
}
func privateInfo(path string, directory bool) (os.FileInfo, error) {
	if err := canonical(path); err != nil {
		return nil, err
	}
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if directory && !fi.IsDir() || !directory && !fi.Mode().IsRegular() || fi.Mode().Perm()&0077 != 0 {
		return nil, errQualification
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || st.Uid != uint32(os.Getuid()) || !directory && st.Nlink != 1 {
		return nil, errQualification
	}
	return fi, nil
}
func identity(fi os.FileInfo) (adoption.ProfileIdentity, error) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return adoption.ProfileIdentity{}, errQualification
	}
	return adoption.ProfileIdentity{Device: uint64(st.Dev), Inode: st.Ino}, nil
}
func stableFile(a, b os.FileInfo) bool {
	return os.SameFile(a, b) && a.Mode() == b.Mode() && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}
func openRegular(path string) (*os.File, os.FileInfo, error) {
	before, err := privateInfo(path, false)
	if err != nil {
		return nil, nil, err
	}
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	f := os.NewFile(uintptr(fd), path)
	held, err := f.Stat()
	if err != nil || !stableFile(before, held) {
		f.Close()
		return nil, nil, errQualification
	}
	return f, held, nil
}
func checkHeld(f *os.File, held os.FileInfo) error {
	after, err := privateInfo(f.Name(), false)
	if err != nil || !stableFile(held, after) {
		return errQualification
	}
	return nil
}
func readPin(pin adoption.PinnedFile) ([]byte, error) {
	if !shaPattern.MatchString(pin.SHA256) {
		return nil, errQualification
	}
	f, held, err := openRegular(pin.Path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	// These are metadata JSON artifacts, not arbitrary profile payloads.
	raw, err := io.ReadAll(io.LimitReader(f, 8*1024*1024+1))
	if err != nil || len(raw) > 8*1024*1024 || sha(raw) != pin.SHA256 {
		return nil, errQualification
	}
	if err = checkHeld(f, held); err != nil {
		return nil, err
	}
	return raw, nil
}
func hashFile(ctx context.Context, path string) (string, os.FileInfo, error) {
	f, held, err := openRegular(path)
	if err != nil {
		return "", nil, err
	}
	defer f.Close()
	h := sha256.New()
	buf := make([]byte, 64*1024)
	for {
		if err = ctx.Err(); err != nil {
			return "", nil, err
		}
		n, readErr := f.Read(buf)
		if n > 0 {
			_, _ = h.Write(buf[:n])
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return "", nil, readErr
		}
	}
	if err = checkHeld(f, held); err != nil {
		return "", nil, err
	}
	return hex.EncodeToString(h.Sum(nil)), held, nil
}
func noSidecars(path string) error {
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(path + suffix); !os.IsNotExist(err) {
			return errQualification
		}
	}
	return nil
}
