package adoption

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
)

func canonicalPath(path string) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return errRecovery
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	if resolved != path {
		return errRecovery
	}
	return nil
}
func privateInfo(path string, uid uint32, directory bool) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if directory && !info.IsDir() || !directory && !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return nil, errRecovery
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st.Uid != uid || !directory && st.Nlink != 1 {
		return nil, errRecovery
	}
	return info, nil
}

// openRegular pins a private regular inode before reading any payload.
func openRegular(path string, uid uint32) (*os.File, os.FileInfo, error) {
	if err := canonicalPath(path); err != nil {
		return nil, nil, err
	}
	before, err := privateInfo(path, uid, false)
	if err != nil {
		return nil, nil, err
	}
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	file := os.NewFile(uintptr(fd), path)
	held, err := file.Stat()
	if err != nil || !os.SameFile(before, held) {
		file.Close()
		return nil, nil, errRecovery
	}
	return file, held, nil
}
func verifyRegular(file *os.File, held os.FileInfo) error {
	after, err := os.Lstat(file.Name())
	if err != nil {
		return err
	}
	if !os.SameFile(held, after) || after.Size() != held.Size() || !after.ModTime().Equal(held.ModTime()) || after.Mode() != held.Mode() {
		return errRecovery
	}
	return nil
}

// Selected JSON artifacts are small and deliberately buffered to preserve exact
// UTF8 bytes. Arbitrary profile payloads use the streaming helpers below.
func readRegular(path string, uid uint32) ([]byte, error) {
	file, held, err := openRegular(path, uid)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	raw, err := io.ReadAll(file)
	if err != nil {
		return nil, err
	}
	if err = verifyRegular(file, held); err != nil {
		return nil, err
	}
	return raw, nil
}
func hashRegular(ctx context.Context, path string, uid uint32) (string, error) {
	file, held, err := openRegular(path, uid)
	if err != nil {
		return "", err
	}
	defer file.Close()
	h := sha256.New()
	if _, err = copyContext(ctx, h, file); err != nil {
		return "", err
	}
	if err = verifyRegular(file, held); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
func copyContext(ctx context.Context, to io.Writer, from io.Reader) (int64, error) {
	buffer := make([]byte, 64*1024)
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		n, readErr := from.Read(buffer)
		if n > 0 {
			written, err := to.Write(buffer[:n])
			total += int64(written)
			if err != nil {
				return total, err
			}
			if written != n {
				return total, io.ErrShortWrite
			}
		}
		if readErr == io.EOF {
			return total, nil
		}
		if readErr != nil {
			return total, readErr
		}
	}
}
func copyRegular(ctx context.Context, source, target, expected string, mode os.FileMode, uid uint32) error {
	from, held, err := openRegular(source, uid)
	if err != nil {
		return err
	}
	defer from.Close()
	to, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	closed := false
	defer func() {
		if !closed {
			_ = to.Close()
		}
	}()
	h := sha256.New()
	if _, err = copyContext(ctx, io.MultiWriter(to, h), from); err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != expected {
		return errRecovery
	}
	if err = verifyRegular(from, held); err != nil {
		return err
	}
	if err = to.Chmod(mode); err != nil {
		return err
	}
	if err = to.Sync(); err != nil {
		return err
	}
	err = to.Close()
	closed = true
	return err
}
func readPinned(pin PinnedFile, uid uint32) ([]byte, error) {
	if !digestPattern.MatchString(pin.SHA256) {
		return nil, errRecovery
	}
	b, err := readRegular(pin.Path, uid)
	if err != nil {
		return nil, err
	}
	if digest(b) != pin.SHA256 {
		return nil, errRecovery
	}
	return b, nil
}
func snapshot(ctx context.Context, root string, uid uint32) (map[string]string, error) {
	if err := canonicalPath(root); err != nil {
		return nil, err
	}
	if _, err := privateInfo(root, uid, true); err != nil {
		return nil, err
	}
	result := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if d.IsDir() {
			info, err := privateInfo(path, uid, true)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			result["\x00dir:"+filepath.ToSlash(rel)] = fmt.Sprintf("%o", info.Mode().Perm())
			return nil
		}
		if !d.Type().IsRegular() {
			return errRecovery
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		key := filepath.ToSlash(rel)
		// Never copy an active SQLite generation or runtime lock into a selected one.
		if key == "ottod.lock" || strings.HasSuffix(key, "-wal") || strings.HasSuffix(key, "-shm") || strings.HasSuffix(key, "-journal") {
			return errors.New("profile contains runtime state; an inactive snapshot is required")
		}
		hash, err := hashRegular(ctx, path, uid)
		if err != nil {
			return err
		}
		result[key] = hash
		info, err := privateInfo(path, uid, false)
		if err != nil {
			return err
		}
		result["\x00mode:"+key] = fmt.Sprintf("%o", info.Mode().Perm())
		return nil
	})
	return result, err
}
func verifySnapshot(ctx context.Context, root string, expected map[string]string, uid uint32) error {
	got, err := snapshot(ctx, root, uid)
	if err != nil {
		return err
	}
	if len(got) != len(expected) {
		return errRecovery
	}
	for key, hash := range expected {
		if got[key] != hash {
			return errRecovery
		}
	}
	return nil
}
func copySnapshot(ctx context.Context, source, target string, files map[string]string, uid uint32) error {
	for key := range files {
		if strings.HasPrefix(key, "\x00dir:") {
			rel := strings.TrimPrefix(key, "\x00dir:")
			if err := os.MkdirAll(filepath.Join(target, filepath.FromSlash(rel)), 0700); err != nil {
				return err
			}
		}
	}
	for rel, hash := range files {
		if strings.HasPrefix(rel, "\x00") {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		from := filepath.Join(source, filepath.FromSlash(rel))
		to := filepath.Join(target, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(to), 0700); err != nil {
			return err
		}
		mode, err := strconv.ParseUint(files["\x00mode:"+rel], 8, 32)
		if err != nil {
			return err
		}
		if err = copyRegular(ctx, from, to, hash, os.FileMode(mode), uid); err != nil {
			return err
		}
	}
	return nil
}
func restoreDirectoryModes(target string, files map[string]string) error {
	var keys []string
	for key := range files {
		if strings.HasPrefix(key, "\x00dir:") {
			keys = append(keys, key)
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(keys)))
	for _, key := range keys {
		mode, err := strconv.ParseUint(files[key], 8, 32)
		if err != nil {
			return err
		}
		if err = os.Chmod(filepath.Join(target, filepath.FromSlash(strings.TrimPrefix(key, "\x00dir:"))), os.FileMode(mode)); err != nil {
			return err
		}
	}
	return nil
}
func writeExclusive(path string, b []byte) error { return writeExclusiveMode(path, b, 0600) }
func writeExclusiveMode(path string, b []byte, mode os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, writeErr := f.Write(b)
	if writeErr == nil {
		writeErr = f.Chmod(mode)
	}
	if writeErr == nil {
		writeErr = f.Sync()
	}
	return errors.Join(writeErr, f.Close())
}
func syncDir(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}
func syncTreeDirs(root string) error {
	var dirs []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if d.IsDir() {
			dirs = append(dirs, p)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		if err = syncDir(dirs[i]); err != nil {
			return err
		}
	}
	return nil
}
