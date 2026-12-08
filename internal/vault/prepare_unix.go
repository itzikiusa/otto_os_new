//go:build darwin || linux

package vault

import (
	"context"
	"golang.org/x/sys/unix"
	"os"
	"otto/internal/core"
)

func (p *preparation) file(ctx context.Context, path, rel string) (PreparedNote, error) {
	release, e := p.acquire(ctx, true)
	if e != nil {
		return PreparedNote{}, e
	}
	defer release()
	fd, e := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if e != nil {
		return PreparedNote{}, dbError("open note", e)
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	before, e := file.Stat()
	if e != nil {
		return PreparedNote{}, dbError("read note", e)
	}
	if !before.Mode().IsRegular() {
		return PreparedNote{}, core.Error{Kind: core.Invalid, Detail: "note is not a regular file"}
	}
	n, e := prepareReader(ctx, file, rel, mtime(before))
	if e != nil {
		return n, e
	}
	after, e := file.Stat()
	if e != nil {
		return PreparedNote{}, dbError("read note", e)
	}
	current, e := os.Lstat(path)
	if e != nil {
		return PreparedNote{}, dbError("read note", e)
	}
	if before.Size() != after.Size() || mtime(before) != mtime(after) || !os.SameFile(before, current) || after.Size() != current.Size() || mtime(after) != mtime(current) || n.Row.Size != after.Size() {
		return PreparedNote{}, core.Error{Kind: core.Conflict, Detail: "note changed during indexing; retry scan"}
	}
	return n, nil
}
