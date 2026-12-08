//go:build darwin || linux

package improve

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestSourceMemorySkipsFIFOWithoutOpening(t *testing.T) {
	t.Parallel()
	root, home := t.TempDir(), t.TempDir()
	path, _ := resolveTarget(root, Memory, "pipe.md", "", home)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = readMemory(root, home); close(done) }()
	select {
	case <-done:
		return
	case <-time.After(500 * time.Millisecond):
	}
	// Release a buggy blocked open before reporting the failure; the private
	// fixture must not leak a read goroutine just to establish its counterexample.
	f, err := os.OpenFile(path, os.O_RDWR|syscall.O_NONBLOCK, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("memory reader did not join")
	}
	t.Fatal("source is_file check must skip FIFO before opening it")
}
