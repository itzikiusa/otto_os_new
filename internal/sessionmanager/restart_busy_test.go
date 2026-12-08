package sessionmanager

import (
	"context"
	"os"
	"otto/internal/sessionmodel"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSourceRestartWouldInterruptGuardsEveryLiveTurnSignal(t *testing.T) {
	quiet := 31 * time.Second
	fresh := 10 * time.Second
	stale := 30*time.Minute + time.Second
	closed, open := false, true
	for _, v := range []struct {
		status sessionmodel.Status
		engine bool
		quiet  time.Duration
		turn   *bool
		age    *time.Duration
		want   bool
	}{{sessionmodel.Idle, false, quiet, &closed, &fresh, false}, {sessionmodel.Idle, false, quiet, nil, nil, false}, {sessionmodel.Working, false, quiet, nil, nil, true}, {sessionmodel.Idle, true, quiet, nil, nil, true}, {sessionmodel.Idle, false, 2 * time.Second, nil, nil, true}, {sessionmodel.Idle, false, quiet, &open, &fresh, true}, {sessionmodel.Idle, false, quiet, &open, &stale, false}, {sessionmodel.Idle, false, 30 * time.Second, nil, nil, false}, {sessionmodel.Idle, false, quiet, &open, nil, false}} {
		if got := RestartWouldInterrupt(v.status, v.engine, v.quiet, v.turn, v.age); got != v.want {
			t.Fatal(v, got)
		}
	}
}
func TestRestartBusyPrivateTranscriptTailAndUnreadableRow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fixture.jsonl")
	if err := os.WriteFile(path, []byte(`{"type":"event_msg","payload":{"type":"task_started","turn_id":"t1"}}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if open := restartArtifactTurnOpen("codex", path); open == nil || !*open {
		t.Fatal(open)
	}
	if err := os.WriteFile(path, []byte(strings.Repeat("x", 256*1024)+"\n"+`{"type":"event_msg","payload":{"type":"task_started","turn_id":"t1"}}`+"\n"+`{"type":"event_msg","payload":{"type":"task_complete","turn_id":"t1"}}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if open := restartArtifactTurnOpen("codex", path); open == nil || *open {
		t.Fatal(open)
	}
	if err := os.WriteFile(path, []byte(strings.Repeat("x", 256*1024+1)), 0600); err != nil {
		t.Fatal(err)
	}
	if tail, err := readRestartTail(path); err != nil || tail != "" {
		t.Fatal(len(tail), err)
	}
	if open := restartArtifactTurnOpen("unknown", path); open != nil {
		t.Fatal(open)
	}
	if open := restartArtifactTurnOpen("codex", filepath.Join(t.TempDir(), "absent")); open != nil {
		t.Fatal(open)
	}
	m, _, _, _ := fixture(t)
	if m.BusyForRestart(context.Background(), "not-live") {
		t.Fatal("not live reportedbusy")
	}
	if !m.busyForRestartSnapshot(context.Background(), "unreadable-row", 31*time.Second) {
		t.Fatal("unreadable row reportedidle")
	}
}
