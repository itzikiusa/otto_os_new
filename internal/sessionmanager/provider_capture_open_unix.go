//go:build darwin || linux

package sessionmanager

import (
	"context"
	"fmt"
	"os"
	"syscall"
)

func openCaptureRegular(ctx context.Context, path string) (*os.File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Opening before fstat is race-safe for FIFO/device replacements only with
	// O_NONBLOCK. Follow normal filesystem links, as the source locator does.
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), path)
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	if !info.Mode().IsRegular() {
		f.Close()
		return nil, fmt.Errorf("provider capture requires a regular file")
	}
	if err := ctx.Err(); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}
