package clickhousetransfer

import (
	"context"
	"errors"
	"io"
	"os"
	"sync"
)

type Spooler struct {
	root    string
	maximum int64
}

func NewSpooler(root string, maximum int64) (*Spooler, error) {
	if root == "" || maximum < 0 {
		return nil, errors.New("owned spool root and nonnegative byte limit are required")
	}
	if e := os.MkdirAll(root, 0700); e != nil {
		return nil, failure("create spool directory", e)
	}
	if e := os.Chmod(root, 0700); e != nil {
		return nil, failure("protect spool directory", e)
	}
	return &Spooler{root: root, maximum: maximum}, nil
}

type Spool struct {
	Size   int64
	path   string
	mu     sync.Mutex
	closed bool
}

func (s *Spool) Open() (*os.File, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, errors.New("transfer spool is closed")
	}
	return os.Open(s.path)
}
func (s *Spool) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	e := os.Remove(s.path)
	if os.IsNotExist(e) {
		return nil
	}
	return e
}

// Spool consumes and closes source. Copy buffers and on-disk bytes stay bounded;
// every unsuccessful copy unlinks only the private file it created.
func (s *Spooler) Spool(ctx context.Context, source io.ReadCloser) (spool *Spool, err error) {
	if source == nil {
		return nil, errors.New("spool source is required")
	}
	defer source.Close()
	stop := context.AfterFunc(ctx, func() { _ = source.Close() })
	defer stop()
	if e := ctx.Err(); e != nil {
		return nil, failure("spool canceled", e)
	}
	file, e := os.CreateTemp(s.root, "transfer-")
	if e != nil {
		return nil, failure("create transfer spool", e)
	}
	ok := false
	defer func() {
		_ = file.Close()
		if !ok {
			_ = os.Remove(file.Name())
		}
	}()
	var size int64
	buf := make([]byte, 64*1024)
	for {
		if e := ctx.Err(); e != nil {
			return nil, failure("spool canceled", e)
		}
		read := buf
		if remain := s.maximum - size; remain < int64(len(read)) {
			read = read[:int(remain)+1]
		}
		n, readErr := source.Read(read)
		if int64(n) > s.maximum-size {
			return nil, errors.New("transfer exceeds configured spool byte limit")
		}
		if n > 0 {
			written, e := file.Write(read[:n])
			size += int64(written)
			report(ctx, "spooling", uint64(written))
			if e != nil {
				return nil, failure("write transfer spool", e)
			}
		}
		if readErr != nil {
			if !errors.Is(readErr, io.EOF) {
				if ctx.Err() != nil {
					readErr = ctx.Err()
				}
				return nil, failure("read transfer spool", readErr)
			}
			break
		}
	}
	if e := ctx.Err(); e != nil {
		return nil, failure("spool canceled", e)
	}
	if e := file.Close(); e != nil {
		return nil, failure("close transfer spool", e)
	}
	ok = true
	return &Spool{Size: size, path: file.Name()}, nil
}
