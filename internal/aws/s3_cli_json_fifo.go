//go:build darwin || linux

package aws

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"

	"golang.org/x/sys/unix"
)

const s3CLIJSONSupported = true

// Each CLI paramfile open gets an independent, complete JSON document. Rotate
// canonical before EOF: an existing reader keeps its old inode, while a later
// open sees the next FIFO. Only FIFO metadata, never payload bytes, reaches disk.
type s3CLIJSONFIFO struct {
	mu              sync.Mutex
	dir, path       string
	active          *os.File
	wake            *os.File
	ctx             context.Context
	cancel          context.CancelFunc
	stopped         bool
	failure         error
	done, watchDone chan struct{}
	stopWatch       func() bool
	closeOnce       sync.Once
	closeErr        error
	openFIFO        func(string, int, uint32) (int, error)
}

func newS3CLIJSONPayload(ctx context.Context, parent string, payload []byte) (s3CLIJSONPayload, error) {
	if _, ok := ctx.Deadline(); !ok {
		return nil, errors.New("S3 CLI JSON source requires an operation deadline")
	}
	dir, err := os.MkdirTemp(parent, "json-fifo-")
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	f := &s3CLIJSONFIFO{dir: dir, path: filepath.Join(dir, "canonical"), ctx: ctx, cancel: cancel, done: make(chan struct{}), watchDone: make(chan struct{}), openFIFO: unix.Open}
	if err = unix.Mkfifo(f.path, 0600); err != nil {
		cancel()
		os.RemoveAll(dir)
		return nil, err
	}
	f.stopWatch = context.AfterFunc(ctx, func() { f.shutdown(); close(f.watchDone) })
	go f.serve(ctx, payload)
	return f, nil
}
func (f *s3CLIJSONFIFO) Path() string             { return f.path }
func (f *s3CLIJSONFIFO) Context() context.Context { return f.ctx }
func (f *s3CLIJSONFIFO) shutdown() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stopped {
		return
	}
	f.stopped = true
	if f.active != nil {
		_ = f.active.Close()
	}
	// A pending blocking Open cannot rotate canonical. Holding the same mutex as
	// rotation, connect this owned reader and keep it until the waiter has joined.
	wake, err := os.OpenFile(f.path, os.O_RDONLY|unix.O_NONBLOCK, 0)
	if err == nil {
		f.wake = wake
	} else if !os.IsNotExist(err) && f.failure == nil {
		f.failure = fmt.Errorf("S3 FIFO cancellation wake failed: %w", err)
	}
}
func (f *s3CLIJSONFIFO) fail(err error) {
	f.mu.Lock()
	failed := !f.stopped && f.failure == nil
	if failed {
		f.failure = err
	}
	f.mu.Unlock()
	// A failed producer must not leave the CLI blocked reopening an unserved FIFO.
	if failed {
		f.cancel()
	}
}
func (f *s3CLIJSONFIFO) open(ctx context.Context, flags int) (int, error) {
	for {
		if err := ctx.Err(); err != nil {
			return -1, err
		}
		f.mu.Lock()
		stopped := f.stopped
		f.mu.Unlock()
		if stopped {
			return -1, context.Canceled
		}
		fd, err := f.openFIFO(f.path, flags, 0)
		if !errors.Is(err, unix.EINTR) {
			return fd, err
		}
		// Signals may interrupt a slow HTTP request's next-reader wait repeatedly.
		// The operation deadline, stopped check and retained wake fd own its bound.
	}
}
func (f *s3CLIJSONFIFO) serve(ctx context.Context, payload []byte) {
	defer close(f.done)
	for {
		fd, err := f.open(ctx, unix.O_WRONLY|unix.O_NONBLOCK|unix.O_CLOEXEC)
		if errors.Is(err, unix.ENXIO) {
			fd, err = f.open(ctx, unix.O_WRONLY|unix.O_CLOEXEC)
		}
		if err != nil {
			f.fail(err)
			return
		}
		if err = unix.SetNonblock(fd, true); err != nil {
			unix.Close(fd)
			f.fail(err)
			return
		}
		file := os.NewFile(uintptr(fd), f.path)
		f.mu.Lock()
		if f.stopped {
			f.mu.Unlock()
			file.Close()
			return
		}
		f.active = file
		f.mu.Unlock()
		deadline, _ := ctx.Deadline()
		if err = file.SetWriteDeadline(deadline); err == nil {
			_, err = io.Copy(file, bytes.NewReader(payload))
		}
		if err != nil {
			file.Close()
			f.fail(err)
			return
		}
		f.mu.Lock()
		if f.stopped {
			f.active = nil
			f.mu.Unlock()
			file.Close()
			return
		}
		next := filepath.Join(f.dir, "next")
		if err = unix.Mkfifo(next, 0600); err == nil {
			err = os.Rename(next, f.path)
		}
		if err == nil {
			err = file.Close()
			f.active = nil
		}
		f.mu.Unlock()
		if err != nil {
			file.Close()
			f.fail(err)
			return
		}
		// There is no guessed read-count limit. The selected CLI owns how often it
		// loads this local parameter; the same operation context bounds all replays.
	}
}
func (f *s3CLIJSONFIFO) Close() error {
	f.closeOnce.Do(func() {
		if !f.stopWatch() {
			<-f.watchDone
		}
		f.shutdown()
		<-f.done
		f.cancel()
		f.mu.Lock()
		if f.wake != nil {
			f.closeErr = f.wake.Close()
			f.wake = nil
		}
		f.closeErr = errors.Join(f.failure, f.closeErr)
		f.mu.Unlock()
		f.closeErr = errors.Join(f.closeErr, os.RemoveAll(f.dir))
	})
	return f.closeErr
}
