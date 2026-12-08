package telemetrycollector

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"
)

const collectorLogLimit int64 = 1024 * 1024

// Active rotation preserves the writer's O_APPEND inode; it is intentionally
// copy-truncate, with the same source copy/truncate concurrent-write loss window.
func copyTruncateIfOver(path string, cap int64) (bool, error) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, errors.New("collector log is not a regular file")
	}
	if info.Size() <= cap {
		return false, nil
	}
	live, err := openOwnedFile(path, os.O_RDWR, 0600)
	if err != nil {
		return false, err
	}
	defer live.Close()
	opened, err := live.Stat()
	if err != nil {
		return false, err
	}
	if !os.SameFile(info, opened) {
		return false, errors.New("collector log identity changed")
	}
	old, err := openOwnedFile(path+".1", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return false, err
	}
	_, copyErr := io.Copy(old, live)
	closeErr := old.Close()
	if copyErr != nil {
		return false, copyErr
	}
	if closeErr != nil {
		return false, closeErr
	}
	current, err := os.Lstat(path)
	if err != nil {
		return false, err
	}
	if !os.SameFile(opened, current) {
		return false, errors.New("collector log identity changed")
	}
	if err := live.Truncate(0); err != nil {
		return false, err
	}
	return true, nil
}
func openCollectorLog(dir string) (*os.File, error) {
	path := filepath.Join(dir, "collector.log")
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() {
			return nil, errors.New("collector log is not a regular file")
		}
		if info.Size() > collectorLogLimit {
			old := path + ".1"
			if prior, err := os.Lstat(old); err == nil && !prior.Mode().IsRegular() {
				return nil, errors.New("rotated collector log is not a regular file")
			}
			if err := os.Rename(path, old); err != nil {
				return nil, err
			}
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	return openOwnedFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
}

type logRotator struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func startLogRotator(path string) *logRotator {
	ctx, cancel := context.WithCancel(context.Background())
	r := &logRotator{cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(r.done)
		timer := time.NewTicker(600 * time.Second)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				_, _ = copyTruncateIfOver(path, collectorLogLimit)
			}
		}
	}()
	return r
}
func (r *logRotator) Close(ctx context.Context) error {
	if r == nil {
		return nil
	}
	r.cancel()
	select {
	case <-r.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
