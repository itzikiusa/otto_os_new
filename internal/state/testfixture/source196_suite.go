package testfixture

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
)

// Source196Suite owns one closed pristine historical template. Each caller gets
// an independent private raw SQL clone; no Store/current migrator is fabricated.
type Source196Suite struct {
	mu                  sync.Mutex
	stateRoot, tempRoot string
	pool                *Pool
	registry            map[string]any
	err                 error
	closed              bool
}

// Capture temporary/path authority before callers change their test environment.
func NewSource196Suite(stateRoot string) *Source196Suite {
	s := &Source196Suite{stateRoot: stateRoot, tempRoot: os.TempDir()}
	if !filepath.IsAbs(s.stateRoot) {
		s.stateRoot, s.err = filepath.Abs(s.stateRoot)
	}
	if !filepath.IsAbs(s.tempRoot) && s.err == nil {
		var cwd string
		cwd, s.err = os.Getwd()
		s.tempRoot = cwd + string(os.PathSeparator) + s.tempRoot
	}
	return s
}

func (s *Source196Suite) initialize(ctx context.Context) (_ *Pool, err error) {
	registry, err := Source196Registry(s.stateRoot)
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(s.tempRoot, "otto-source196-suite-")
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(dir)
		}
	}()
	p := &Pool{dir: dir, template: filepath.Join(dir, "source196.db")}
	db, err := CreateSource196(ctx, s.stateRoot, p.template, registry)
	if err != nil {
		return nil, err
	}
	var busy, pages, done int
	checkpointErr := db.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &pages, &done)
	if err = errors.Join(checkpointErr, db.Close()); err != nil {
		return nil, err
	}
	if busy != 0 || pages != done {
		return nil, errors.New("testfixture: historical template checkpoint incomplete")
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
	s.registry = registry
	return p, nil
}

type source196ContextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r source196ContextReader) Read(buffer []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(buffer)
}

// Clone streams only from the sealed template and opens the NEW clone without
// host migrations. It never overwrites an existing destination or shares inodes.
func (s *Source196Suite) Clone(ctx context.Context, path string) (_ *sql.DB, err error) {
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, errors.New("testfixture: historical suite is closed")
	}
	if s.pool == nil && s.err == nil {
		s.pool, s.err = s.initialize(ctx)
	}
	if s.err != nil {
		return nil, s.err
	}
	p := s.pool
	if err = p.checkTemplate(); err != nil {
		return nil, err
	}
	if !filepath.IsAbs(path) {
		return nil, errors.New("testfixture: explicit absolute historical clone path required")
	}
	from, err := os.Open(p.template)
	if err != nil {
		return nil, err
	}
	defer from.Close()
	held, err := from.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(p.identity, held) {
		return nil, errors.New("testfixture: historical template replaced")
	}
	to, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return nil, err
	}
	created, err := to.Stat()
	if err != nil {
		to.Close()
		return nil, err
	}
	defer func() {
		if err != nil {
			if info, e := os.Lstat(path); e == nil && os.SameFile(created, info) {
				_ = os.Remove(path)
			}
		}
	}()
	hash := sha256.New()
	_, copyErr := io.CopyBuffer(io.MultiWriter(to, hash), source196ContextReader{ctx, from}, make([]byte, 64*1024))
	if err = errors.Join(copyErr, to.Sync(), to.Close(), from.Close()); err != nil {
		return nil, err
	}
	if !bytes.Equal(hash.Sum(nil), p.digest[:]) {
		return nil, errors.New("testfixture: historical template copy checksum changed")
	}
	if err = p.checkTemplate(); err != nil {
		return nil, err
	}
	db, err := OpenSource196(ctx, path)
	if err != nil {
		return nil, err
	}
	if err = ValidateSource196(ctx, db, s.registry); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// Close joins outstanding template copies and removes only this suite's private
// sealed template. Returned clones remain independently owned by their callers.
func (s *Source196Suite) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	if s.pool != nil {
		return s.pool.Close()
	}
	return nil
}
