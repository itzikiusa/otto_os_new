//go:build darwin || linux

package aws

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// Valid slow CLI calls may leave the producer waiting for its next paramfile
// reader across many SIGURG interruptions. Probe-only64caps must not reach users.
func TestS3CLIJSONOpenRetriesMoreThan64Interrupts(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	calls := 0
	f := &s3CLIJSONFIFO{path: "unused-owned-fixture", openFIFO: func(string, int, uint32) (int, error) {
		calls++
		if calls <= 128 {
			return -1, unix.EINTR
		}
		return 123, nil
	}}
	fd, err := f.open(ctx, unix.O_WRONLY|unix.O_CLOEXEC)
	if err != nil || fd != 123 || calls != 129 {
		t.Fatal("slow interrupted wait was capped", fd, calls, err)
	}
}
func TestS3CLIJSONInterruptedOpenHonorsCancellationAndStoppedOwner(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	calls := 0
	f := &s3CLIJSONFIFO{path: "unused-owned-fixture", openFIFO: func(string, int, uint32) (int, error) {
		calls++
		if calls == 129 {
			cancel()
		}
		return -1, unix.EINTR
	}}
	if _, err := f.open(ctx, unix.O_WRONLY|unix.O_CLOEXEC); !errors.Is(err, context.Canceled) || calls != 129 {
		t.Fatal("interrupted wait lost cancellation", calls, err)
	}
	f.stopped = true
	if _, err := f.open(context.Background(), unix.O_WRONLY); !errors.Is(err, context.Canceled) || calls != 129 {
		t.Fatal("stopped owner reopened FIFO", calls, err)
	}
}
func TestS3CLIJSONProducerFailureCancelsOnlyItsCallAndJoins(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	raw := []byte(`{"Body":"cHJpdmF0ZQ=="}`)
	payload, err := newS3CLIJSONPayload(ctx, t.TempDir(), raw)
	if err != nil {
		t.Fatal(err)
	}
	defer payload.Close()
	f := payload.(*s3CLIJSONFIFO)
	// Force the real post-copy rotation syscall to fail. The CLI call's derived
	// context must cancel promptly instead of waiting until its hour-long deadline.
	if err = os.WriteFile(filepath.Join(f.dir, "next"), []byte("owned failure sentinel"), 0600); err != nil {
		t.Fatal(err)
	}
	fd, err := unix.Open(f.path, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	select {
	case <-payload.Context().Done():
	case <-ctx.Done():
		t.Fatal("producer error did not cancel CLI call")
	}
	if ctx.Err() != nil {
		t.Fatal("producer failure canceled/expired caller context", ctx.Err())
	}
	if err = payload.Close(); err == nil || !strings.Contains(err.Error(), "file exists") {
		t.Fatal("rotation failure diagnostic lost", err)
	}
	select {
	case <-f.done:
	default:
		t.Fatal("producer not joined")
	}
	got := make([]byte, len(raw)+1)
	n, err := unix.Read(fd, got)
	if err != nil || !bytes.Equal(got[:n], raw) {
		t.Fatal("producer error changed bytes before failed rotation", n, err)
	}
	if _, err = os.Lstat(f.dir); !os.IsNotExist(err) {
		t.Fatal("owned metadata survived producer join", err)
	}
}
func TestS3CLIJSONCloseJoinsPendingReaderAndRemovesOnlyOwnedMetadata(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	parent := t.TempDir()
	sentinel := filepath.Join(parent, "caller-owned")
	if err := os.WriteFile(sentinel, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	payload, err := newS3CLIJSONPayload(ctx, parent, []byte(`{"Body":""}`))
	if err != nil {
		t.Fatal(err)
	}
	f := payload.(*s3CLIJSONFIFO)
	if err = payload.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-f.done:
	default:
		t.Fatal("pending open waiter unjoined")
	}
	if _, err = os.Lstat(f.dir); !os.IsNotExist(err) {
		t.Fatal("owned metadata remained", err)
	}
	if got, err := os.ReadFile(sentinel); err != nil || string(got) != "keep" {
		t.Fatal("unrelated caller metadata changed", err)
	}
}
