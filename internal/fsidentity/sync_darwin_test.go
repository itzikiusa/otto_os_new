//go:build darwin

package fsidentity

import (
	"errors"
	"testing"

	"golang.org/x/sys/unix"
)

func TestFullSyncRetriesOnlyInterruptedAppleCommand(t *testing.T) {
	// Compile the production descriptor API, but execute only the injected
	// primitive. Actual F_FULLFSYNC/private-file execution is root-owned.
	var _ func(int) error = SyncAll
	calls := 0
	err := FullSync(123, func(fd uintptr, cmd, arg int) (int, error) {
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
		t.Fatal(err, calls)
	}
}

func TestFullSyncDoesNotFallbackForUnsupportedAppleCommand(t *testing.T) {
	calls := 0
	err := FullSync(123, func(uintptr, int, int) (int, error) {
		calls++
		return 0, unix.EINVAL
	})
	if !errors.Is(err, unix.EINVAL) || calls != 1 {
		t.Fatal(err, calls)
	}
}
