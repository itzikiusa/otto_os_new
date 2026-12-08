// Package testfixture amortizes migration DDL for isolated feature tests. It is
// deliberately separate from production state.Open and discovers no profiles.
package testfixture

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"

	"otto/internal/state"
)

// Pool owns one closed, sealed database initialized by the production opener.
// Callers own and close every clone independently, before their temp-root cleanup.
type Pool struct {
	mu       sync.RWMutex
	dir      string
	template string
	identity os.FileInfo
	digest   [32]byte
	closed   bool
}

// New creates a template beneath an existing disposable test directory. Nothing
// outside the unique directory it creates is changed, including on failure.
func New(ctx context.Context, parent string) (_ *Pool, err error) {
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(parent, "otto-state-template-")
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			os.RemoveAll(dir)
		}
	}()
	p := &Pool{dir: dir, template: filepath.Join(dir, "state.db")}
	s, err := state.Open(ctx, p.template)
	if err != nil {
		return nil, err
	}
	var busy, pages, done int
	checkpointErr := s.Writer.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &pages, &done)
	closeErr := s.Close()
	if err = errors.Join(checkpointErr, closeErr); err != nil {
		return nil, err
	}
	if busy != 0 || pages != done {
		return nil, errors.New("testfixture: incomplete template checkpoint")
	}
	if err = noSidecars(p.template); err != nil {
		return nil, err
	}
	if err = os.Chmod(p.template, 0400); err != nil {
		return nil, err
	}
	p.identity, err = os.Lstat(p.template)
	if err != nil {
		return nil, err
	}
	p.digest, err = hashFile(p.template)
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	return p, nil
}

// Clone copies the immutable template to a unique owner-only directory, then
// reopens it normally. WAL, SHM, handles and mutable rows are never shared.
func (p *Pool) Clone(ctx context.Context, parent string) (store *state.Store, path string, err error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.closed {
		return nil, "", errors.New("testfixture: pool is closed")
	}
	if err = ctx.Err(); err != nil {
		return nil, "", err
	}
	if err = p.checkTemplate(); err != nil {
		return nil, "", err
	}
	src, err := os.Open(p.template)
	if err != nil {
		return nil, "", err
	}
	defer src.Close()
	st, err := src.Stat()
	if err != nil {
		return nil, "", err
	}
	if !os.SameFile(p.identity, st) {
		return nil, "", errors.New("testfixture: template identity changed")
	}
	dir, err := os.MkdirTemp(parent, "otto-state-clone-")
	if err != nil {
		return nil, "", err
	}
	defer func() {
		if err != nil {
			os.RemoveAll(dir)
		}
	}()
	path = filepath.Join(dir, "state.db")
	dst, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return nil, "", err
	}
	h := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(dst, h), src)
	closeErr := dst.Close()
	if err = errors.Join(copyErr, closeErr); err != nil {
		return nil, "", err
	}
	if string(h.Sum(nil)) != string(p.digest[:]) {
		return nil, "", errors.New("testfixture: template copy checksum changed")
	}
	if err = p.checkTemplate(); err != nil {
		return nil, "", err
	}
	if err = ctx.Err(); err != nil {
		return nil, "", err
	}
	store, err = state.Open(ctx, path)
	if err != nil {
		return nil, "", err
	}
	return store, path, nil
}

func (p *Pool) checkTemplate() error {
	if err := noSidecars(p.template); err != nil {
		return err
	}
	st, err := os.Lstat(p.template)
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() || st.Mode().Perm() != 0400 || !os.SameFile(p.identity, st) || st.Size() != p.identity.Size() || !st.ModTime().Equal(p.identity.ModTime()) {
		return errors.New("testfixture: sealed template changed")
	}
	return nil
}
func noSidecars(path string) error {
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(path + suffix); !os.IsNotExist(err) {
			if err != nil {
				return err
			}
			return fmt.Errorf("testfixture: template has SQLite sidecar %s", suffix)
		}
	}
	return nil
}
func hashFile(path string) ([32]byte, error) {
	var digest [32]byte
	f, err := os.Open(path)
	if err != nil {
		return digest, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return digest, err
	}
	copy(digest[:], h.Sum(nil))
	return digest, nil
}

// Close removes only the sealed template. It neither closes nor removes clones.
func (p *Pool) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil
	}
	p.closed = true
	return os.RemoveAll(p.dir)
}
