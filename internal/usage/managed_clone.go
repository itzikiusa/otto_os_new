package usage

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// cloneAnalyticsState requires an already quiescent source. The install action
// must join the old writer/server before calling it. It never follows a source
// symlink while copying bytes and never hardlinks source files into a candidate.
// A failed partial clone remains in its exclusive owned directory for diagnosis.
func cloneAnalyticsState(ctx context.Context, source, ownedParent string) (string, error) {
	if ctx == nil {
		return "", errors.New("analytics clone requires a lifetime")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if !filepath.IsAbs(source) || !filepath.IsAbs(ownedParent) {
		return "", errors.New("analytics clone requires absolute owned paths")
	}
	sourceBefore, err := os.Lstat(source)
	if err != nil {
		return "", err
	}
	if !sourceBefore.IsDir() {
		return "", errors.New("analytics source must be a nonsymlink directory")
	}
	canonical, err := filepath.EvalSymlinks(source)
	if err != nil {
		return "", err
	}
	parentCanonical, err := filepath.EvalSymlinks(ownedParent)
	if err != nil {
		return "", err
	}
	if confinedAnalyticsPath(canonical, parentCanonical) {
		return "", errors.New("clone parent must be outside source analytics tree")
	}
	src, err := openCloneDirectory(source)
	if err != nil {
		return "", err
	}
	defer src.Close()
	sourceInfo, err := src.Stat()
	if err != nil || !os.SameFile(sourceBefore, sourceInfo) {
		return "", errors.Join(err, errors.New("analytics source incarnation changed"))
	}
	parent, err := openCloneDirectory(ownedParent)
	if err != nil {
		return "", err
	}
	defer parent.Close()
	parentInfo, err := parent.Stat()
	if err != nil {
		return "", err
	}
	if parentInfo.Mode().Perm() != 0700 {
		return "", errors.New("analytics clone parent must be private0700")
	}
	name, clone, err := newCloneDirectory(int(parent.Fd()), parentCanonical)
	if err != nil {
		return "", err
	}
	defer clone.Close()
	clonePath := filepath.Join(parentCanonical, name)
	cloneInfo, err := clone.Stat()
	if err != nil {
		return "", err
	}
	resolver := func(relative, link string) (string, error) {
		return resolveAnalyticsLink(src, canonical, filepath.Clean(source), relative, link)
	}
	if err = copyAnalyticsDirectory(ctx, src, clone, canonical, "", resolver); err != nil {
		return "", fmt.Errorf("partial owned analytics clone retained at %s: %w", clonePath, err)
	}
	if err = clone.Sync(); err != nil {
		return "", err
	}
	if err = ctx.Err(); err != nil {
		return "", err
	}
	if err = checkCloneEntry(int(parent.Fd()), name, cloneInfo, true); err != nil {
		return "", err
	}
	current, err := os.Lstat(source)
	if err != nil || !os.SameFile(sourceInfo, current) {
		return "", errors.Join(err, errors.New("source path changed during snapshot"))
	}
	current, err = os.Lstat(ownedParent)
	if err != nil || !os.SameFile(parentInfo, current) {
		return "", errors.Join(err, errors.New("clone parent path changed during snapshot"))
	}
	if err = parent.Sync(); err != nil {
		return "", err
	}
	return clonePath, nil
}
func confinedAnalyticsPath(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && !filepath.IsAbs(rel) && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}
func openCloneDirectory(path string) (*os.File, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), path), nil
}
func newCloneDirectory(parent int, parentPath string) (string, *os.File, error) {
	for attempt := 0; attempt < 8; attempt++ {
		var nonce [16]byte
		if _, err := rand.Read(nonce[:]); err != nil {
			return "", nil, err
		}
		name := "data-" + hex.EncodeToString(nonce[:])
		if err := unix.Mkdirat(parent, name, 0700); err != nil {
			if errors.Is(err, unix.EEXIST) {
				continue
			}
			return "", nil, err
		}
		fd, err := unix.Openat(parent, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			return "", nil, err
		}
		file := os.NewFile(uintptr(fd), filepath.Join(parentPath, name))
		info, err := file.Stat()
		if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
			_ = file.Close()
			return "", nil, errors.Join(err, errors.New("new clone directory identity is not private"))
		}
		return name, file, nil
	}
	return "", nil, errors.New("analytics clone directory allocation collided")
}
func checkCloneEntry(parent int, name string, want os.FileInfo, directory bool) error {
	flags := unix.O_RDONLY | unix.O_NONBLOCK | unix.O_NOFOLLOW | unix.O_CLOEXEC
	if directory {
		flags |= unix.O_DIRECTORY
	}
	fd, err := unix.Openat(parent, name, flags, 0)
	if err != nil {
		return err
	}
	file := os.NewFile(uintptr(fd), name)
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(want, info) {
		return errors.New("analytics clone entry incarnation changed")
	}
	return nil
}
func copyAnalyticsDirectory(ctx context.Context, source, target *os.File, sourceRoot, relative string, resolve analyticsLinkResolver) error {
	before, err := source.Stat()
	if err != nil {
		return err
	}
	for {
		if err = ctx.Err(); err != nil {
			return err
		}
		entries, readErr := source.ReadDir(128)
		for _, entry := range entries {
			if err = ctx.Err(); err != nil {
				return err
			}
			name := entry.Name()
			var st unix.Stat_t
			if err = unix.Fstatat(int(source.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
				return err
			}
			switch st.Mode & unix.S_IFMT {
			case unix.S_IFDIR:
				if err = copyAnalyticsChildDirectory(ctx, source, target, sourceRoot, relative, name, st, resolve); err != nil {
					return err
				}
			case unix.S_IFREG:
				if err = copyAnalyticsFile(ctx, source, target, name, st); err != nil {
					return err
				}
			case unix.S_IFLNK:
				var text [4096]byte
				n, e := unix.Readlinkat(int(source.Fd()), name, text[:])
				if e != nil {
					return e
				}
				if n == len(text) {
					return errors.New("analytics link target exceeds bounded path size")
				}
				link := string(text[:n])
				resolved, e := resolve(relative, link)
				if e != nil {
					return e
				}
				if filepath.IsAbs(link) {
					base := relative
					if base == "" {
						base = "."
					}
					link, e = filepath.Rel(base, resolved)
					if e != nil {
						return e
					}
				}
				if err = unix.Symlinkat(link, int(target.Fd()), name); err != nil {
					return err
				}
			default:
				return errors.New("analytics snapshot refuses nonregular special file")
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return readErr
		}
	}
	after, err := source.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) {
		return errors.New("analytics source directory changed during snapshot")
	}
	return target.Sync()
}
func copyAnalyticsChildDirectory(ctx context.Context, source, target *os.File, sourceRoot, relative, name string, want unix.Stat_t, resolve analyticsLinkResolver) error {
	fd, err := unix.Openat(int(source.Fd()), name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	child := os.NewFile(uintptr(fd), name)
	defer child.Close()
	var actual unix.Stat_t
	if err = unix.Fstat(fd, &actual); err != nil {
		return err
	}
	if actual.Dev != want.Dev || actual.Ino != want.Ino {
		return errors.New("analytics source directory incarnation changed")
	}
	if err = unix.Mkdirat(int(target.Fd()), name, 0700); err != nil {
		return err
	}
	outfd, err := unix.Openat(int(target.Fd()), name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	out := os.NewFile(uintptr(outfd), name)
	defer out.Close()
	if err = copyAnalyticsDirectory(ctx, child, out, sourceRoot, filepath.Join(relative, name), resolve); err != nil {
		return err
	}
	var present unix.Stat_t
	if err = unix.Fstatat(int(source.Fd()), name, &present, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return err
	}
	if present.Dev != want.Dev || present.Ino != want.Ino {
		return errors.New("analytics source directory replaced during snapshot")
	}
	return nil
}

type cloneReader struct {
	ctx    context.Context
	source io.Reader
}

func (r cloneReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.source.Read(p)
}
func copyAnalyticsFile(ctx context.Context, source, target *os.File, name string, want unix.Stat_t) (err error) {
	fd, err := unix.Openat(int(source.Fd()), name, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	input := os.NewFile(uintptr(fd), name)
	defer input.Close()
	var actual unix.Stat_t
	if err = unix.Fstat(fd, &actual); err != nil {
		return err
	}
	if actual.Dev != want.Dev || actual.Ino != want.Ino {
		return errors.New("analytics source file incarnation changed")
	}
	before, err := input.Stat()
	if err != nil {
		return err
	}
	if !before.Mode().IsRegular() || before.Size() < 0 || before.Size() == math.MaxInt64 {
		return errors.New("invalid analytics source regular file")
	}
	outfd, err := unix.Openat(int(target.Fd()), name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return err
	}
	output := os.NewFile(uintptr(outfd), name)
	defer func() { err = errors.Join(err, output.Close()) }()
	count, err := io.CopyBuffer(output, io.LimitReader(cloneReader{ctx, input}, before.Size()+1), make([]byte, 32<<10))
	if err != nil {
		return err
	}
	if count != before.Size() {
		return errors.New("analytics source file changed size during snapshot")
	}
	after, err := input.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(before, after) || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) || before.Mode() != after.Mode() {
		return errors.New("analytics source file changed during snapshot")
	}
	if err = checkCloneEntry(int(source.Fd()), name, before, false); err != nil {
		return err
	}
	if err = output.Chmod(before.Mode().Perm() & 0700); err != nil {
		return err
	}
	return output.Sync()
}
