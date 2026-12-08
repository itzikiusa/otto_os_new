//go:build darwin || linux

package desktopipc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"otto/internal/processidentity"
	"path/filepath"
	"syscall"
)

// Artifact is selected by trusted root composition, never supplied over IPC.
type Artifact struct{ Path, SHA256 string }
type trustedFile struct {
	file            *os.File
	path, canonical string
	info            os.FileInfo
}

func sameStamp(a, b os.FileInfo) bool {
	aS, aN := changeStamp(a)
	bS, bN := changeStamp(b)
	return os.SameFile(a, b) && a.Size() == b.Size() && a.Mode() == b.Mode() && a.ModTime().Equal(b.ModTime()) && aS == bS && aN == bN
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}
func openTrusted(ctx context.Context, a Artifact) (out *trustedFile, err error) {
	if ctx == nil || a.Path == "" || !filepath.IsAbs(a.Path) {
		return nil, ErrUnauthorized
	}
	expected, e := hex.DecodeString(a.SHA256)
	if e != nil || len(expected) != sha256.Size {
		return nil, ErrUnauthorized
	}
	if e = ctx.Err(); e != nil {
		return nil, e
	}
	f, e := os.OpenFile(a.Path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if e != nil {
		return nil, errors.Join(ErrUnauthorized, e)
	}
	defer func() {
		if err != nil {
			_ = f.Close()
		}
	}()
	before, e := f.Stat()
	if e != nil {
		return nil, e
	}
	if !before.Mode().IsRegular() || before.Mode().Perm()&0111 == 0 {
		return nil, ErrUnauthorized
	}
	h := sha256.New()
	if _, e = io.Copy(h, contextReader{ctx, f}); e != nil {
		return nil, e
	}
	after, e := f.Stat()
	if e != nil {
		return nil, e
	}
	if !sameStamp(before, after) || !bytes.Equal(h.Sum(nil), expected) {
		return nil, ErrUnauthorized
	}
	canonical, e := filepath.EvalSymlinks(a.Path)
	if e != nil {
		return nil, e
	}
	current, e := os.Stat(a.Path)
	if e != nil || !sameStamp(after, current) {
		return nil, ErrUnauthorized
	}
	return &trustedFile{f, a.Path, canonical, after}, nil
}
func (t *trustedFile) unchanged(executable string) error {
	if t == nil || t.file == nil {
		return ErrUnauthorized
	}
	canonical, err := filepath.EvalSymlinks(executable)
	if err != nil || canonical != t.canonical {
		return ErrUnauthorized
	}
	expected, err := filepath.EvalSymlinks(t.path)
	if err != nil || expected != t.canonical {
		return ErrUnauthorized
	}
	current, err := os.Stat(t.path)
	if err != nil || !sameStamp(t.info, current) {
		return ErrUnauthorized
	}
	pinned, err := t.file.Stat()
	if err != nil || !sameStamp(t.info, pinned) {
		return ErrUnauthorized
	}
	return nil
}
func cloneIdentity(v processidentity.Basic) processidentity.Basic {
	if v.RealUID != nil {
		u := *v.RealUID
		v.RealUID = &u
	}
	if v.Executable != nil {
		p := *v.Executable
		v.Executable = &p
	}
	return v
}
func sameIdentity(a, b processidentity.Basic) bool {
	return a.PID != 0 && a.PID == b.PID && a.Birth == b.Birth && !a.Zombie && !b.Zombie && a.RealUID != nil && b.RealUID != nil && *a.RealUID == *b.RealUID && a.Executable != nil && b.Executable != nil && *a.Executable == *b.Executable
}
func inspectPeer(ctx context.Context, inspector *processidentity.Inspector, pid, uid uint32, t *trustedFile, expected *processidentity.Basic) (processidentity.Basic, error) {
	if inspector == nil || pid == 0 {
		return processidentity.Basic{}, ErrUnauthorized
	}
	before, err := inspector.InspectBasic(ctx, processidentity.PID(pid))
	if err != nil {
		return processidentity.Basic{}, err
	}
	if before == nil || before.Zombie || before.RealUID == nil || *before.RealUID != uid || before.Executable == nil {
		return processidentity.Basic{}, ErrUnauthorized
	}
	if expected != nil && !sameIdentity(*before, *expected) {
		return processidentity.Basic{}, processidentity.ErrChanged
	}
	if err = t.unchanged(*before.Executable); err != nil {
		return processidentity.Basic{}, err
	}
	after, err := inspector.InspectBasic(ctx, before.PID)
	if err != nil {
		return processidentity.Basic{}, err
	}
	if after == nil || !sameIdentity(*before, *after) {
		return processidentity.Basic{}, processidentity.ErrChanged
	}
	if err = ctx.Err(); err != nil {
		return processidentity.Basic{}, err
	}
	return cloneIdentity(*after), nil
}
