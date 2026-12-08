package channels

import (
	"context"
	"os"
	"otto/internal/chronotime"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRelayTruncationResetsCodexActiveTurn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	initial := `{"type":"event_msg","payload":{"type":"task_started","turn_id":"old"},"pad":"` + strings.Repeat("x", 1000) + `"}` + "\n"
	if e := os.WriteFile(path, []byte(initial), 0600); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events := make(chan RelayEvent, 2)
	done := make(chan struct{})
	polls := &atomic.Uint64{}
	go func() {
		defer close(done)
		relayTail(ctx, path, nil, "codex", "", nil, func(e RelayEvent) { events <- e }, relayCadence{10 * time.Millisecond, 20 * time.Millisecond}, polls)
	}()
	deadline := time.After(time.Second)
	for polls.Load() < 2 {
		select {
		case <-deadline:
			t.Fatal("initial record not polled")
		case <-time.After(time.Millisecond):
		}
	}
	replacement := `{"type":"event_msg","payload":{"type":"task_complete","turn_id":"old","last_agent_message":"must not leak previous turn"}}` + "\n"
	if e := os.WriteFile(path, []byte(replacement), 0600); e != nil {
		t.Fatal(e)
	}
	select {
	case e := <-events:
		t.Fatal("truncated file inherited old active turn", e)
	case <-time.After(80 * time.Millisecond):
	}
	cancel()
	<-done
}
func TestSourceRelayCadenceLiteralAssertions(t *testing.T) {
	c := relayCadence{300 * time.Millisecond, 3 * time.Second}
	for _, tc := range []struct {
		on   bool
		n    uint32
		want time.Duration
	}{{true, 50, 300 * time.Millisecond}, {false, 0, 300 * time.Millisecond}, {false, 1, 600 * time.Millisecond}, {false, 3, 2400 * time.Millisecond}, {false, 4, 3 * time.Second}, {false, ^uint32(0), 3 * time.Second}} {
		if got := c.delay(tc.on, tc.n); got != tc.want {
			t.Fatal(tc, got)
		}
	}
}

func TestRelayHistoryMarginUsesChronoLeapArithmetic(t *testing.T) {
	since, e := chronotime.ParseRFC3339("2016-07-08T03:05:60.300Z")
	if e != nil {
		t.Fatal(e)
	}
	old := `{"timestamp":"2016-07-08T03:04:00.200Z","pad":"` + strings.Repeat("x", 200) + `"}` + "\n"
	path := filepath.Join(t.TempDir(), "leap-history.jsonl")
	body := strings.Repeat(old, 4000) + `{"timestamp":"2016-07-08T03:06:00.300Z"}` + "\n"
	if e = os.WriteFile(path, []byte(body), 0600); e != nil {
		t.Fatal(e)
	}
	// chrono's leap-aware (since - 120s) is 03:04:00.300, not the invented
	// 03:03:60.300 obtained by subtracting Unix seconds while retaining leap ns.
	if start := relayHistoryStart(path, uint64(len(body)), since); start == 0 {
		t.Fatal("leap margin failed to recognize older bounded chunk")
	}
}
