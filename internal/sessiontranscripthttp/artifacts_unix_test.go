//go:build unix

package sessiontranscripthttp

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestArtifactReadRejectsSwappedFIFOWithoutDrain(t *testing.T) {
	p := filepath.Join(t.TempDir(), "fifo")
	if e := syscall.Mkfifo(p, 0600); e != nil {
		t.Fatal(e)
	}
	defer os.Remove(p)
	done := make(chan error, 1)
	go func() { _, e := readArtifactCapped(p, 8); done <- e }()
	select {
	case e := <-done:
		if e == nil {
			t.Fatal("FIFO admitted")
		}
	case <-time.After(time.Second):
		t.Fatal("FIFO open blocked")
	}
}
