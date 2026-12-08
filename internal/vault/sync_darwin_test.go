//go:build darwin

package vault

import (
	"errors"
	"golang.org/x/sys/unix"
	"os"
	"testing"
)

func TestFullSyncUsesRustAppleCommandAndRetriesInterruptedCall(t *testing.T) {
	calls := 0
	err := fullSync(123, func(fd uintptr, cmd, arg int) (int, error) {
		calls++
		if fd != 123 || cmd != unix.F_FULLFSYNC || arg != 0 {
			t.Fatalf("wrong syscall: %d %d %d", fd, cmd, arg)
		}
		if calls == 1 {
			return 0, unix.EINTR
		}
		return 0, nil
	})
	if err != nil || calls != 2 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
}
func TestFullSyncDoesNotFallbackAfterUnsupportedCommand(t *testing.T) {
	calls := 0
	err := fullSync(123, func(uintptr, int, int) (int, error) { calls++; return 0, unix.EINVAL })
	if !errors.Is(err, unix.EINVAL) || calls != 1 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
}
func TestNoteSyncAcceptsOwnedRegularFile(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "note-")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err = f.WriteString("private durability fixture"); err != nil {
		t.Fatal(err)
	}
	if err = syncNoteFile(int(f.Fd())); err != nil {
		t.Fatal(err)
	}
}
