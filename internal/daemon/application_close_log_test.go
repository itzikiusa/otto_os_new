package daemon

import (
	"log/slog"
	"strings"
	"syscall"
	"testing"
)

func TestApplicationRetainedOwnerRetriesDeduplicateIdenticalFailureLogs(t *testing.T) {
	var output synchronizedShutdownLog
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&output, nil)))
	defer slog.SetDefault(old)
	var state applicationCloseState
	prepare := func() []applicationCloseStep {
		return []applicationCloseStep{{"private-dedup-native", func() error { return syscall.EPERM }}}
	}
	for i := 0; i < 5; i++ {
		if state.run(func() bool { return state.closeOwners(prepare) }) {
			t.Fatal("unproved original owner claimed complete")
		}
	}
	if got := strings.Count(output.String(), "owner=private-dedup-native"); got != 1 {
		t.Fatal("persistent cleanup failure logged on every retained retry", got, output.String())
	}
}
