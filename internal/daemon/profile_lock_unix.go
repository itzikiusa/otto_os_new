//go:build darwin || linux

package daemon

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// acquireProfile holds the source-compatible ottod.lock inode until all state
// and request handlers have stopped. Never unlink it: waiters may hold its inode.
func acquireProfile(dataDir string) (*os.File, error) {
	if dataDir == "" {
		dataDir = "."
	}
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		return nil, fmt.Errorf("create profile directory: %w", err)
	}
	directory, err := filepath.EvalSymlinks(dataDir)
	if err != nil {
		return nil, fmt.Errorf("resolve profile directory: %w", err)
	}
	directory, err = filepath.Abs(directory)
	if err != nil {
		return nil, fmt.Errorf("resolve absolute profile directory: %w", err)
	}
	lock, err := os.OpenFile(filepath.Join(directory, "ottod.lock"), os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0600)
	if err != nil {
		return nil, fmt.Errorf("open profile lock %s: %w", directory, err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		return nil, fmt.Errorf("profile %s is already in use or cannot be locked: %w; choose a separate OTTO_DATA_DIR for another daemon", directory, err)
	}
	return lock, nil
}
