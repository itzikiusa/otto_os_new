package agentrun

import (
	"context"
	"os"
	"otto/internal/pty"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/transcript"
	"path/filepath"
	"testing"
	"time"
)

func TestSourceWatchGuardHoldsOnlyPendingAndBounded(t *testing.T) {
	now := time.Now()
	scan := transcript.ClaudeScan{Pending: []transcript.PendingTask{{ID: "task-1", Kind: transcript.TaskAgent}, {ID: "task-2", Kind: transcript.TaskAgent}}}
	held := now.Add(-time.Minute)
	if GuardDecisionFor(true, &scan, &held, now) != GuardHold {
		t.Fatal("did not hold pending")
	}
	scan.Pending = nil
	if GuardDecisionFor(true, &scan, &held, now) != GuardAdopt {
		t.Fatal("did not adopt settled")
	}
	scan.Pending = []transcript.PendingTask{{ID: "task-1"}}
	stale := now.Add(-HoldLingerCap - time.Second)
	if GuardDecisionFor(true, &scan, &stale, now) != GuardAdoptAfterCap {
		t.Fatal("unbounded hold")
	}
	if GuardDecisionFor(false, &scan, nil, now) != GuardAdopt {
		t.Fatal("missing file hold")
	}
	if got := LensProgressNote([]string{"correctness", "security", "test"}, 6, 2); got != "lenses 3/6 done · correctness ✓ security ✓ test ✓ · 2 sub-agents running" {
		t.Fatal(got)
	}
	if got := LensProgressNote(nil, 4, 4); got != "lenses 0/4 done · 4 sub-agents running" {
		t.Fatal(got)
	}
	var guard WatchGuard
	if guard.PendingAware || len(guard.LensFiles) != 0 {
		t.Fatal("default guard changes legacy")
	}
}
func TestSourceWatchLastChanceResultFromRealExitedPTY(t *testing.T) {
	f := newManagedFixture(t, nil)
	path := filepath.Join(t.TempDir(), "findings.json")
	provider := "fixture"
	script := "printf '[]' > '" + path + "'; printf done; exit 0"
	row, e := f.manager.Create(context.Background(), f.ws, f.user.ID, sessionmanager.CreateRequest{Kind: sessionmodel.Agent, Provider: &provider}, &pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", script}, CWD: &f.ws.RootPath})
	if e != nil {
		t.Fatal(e)
	}
	h := f.manager.LiveHandle(row.ID)
	if h != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, e = h.Wait(ctx); e != nil {
			t.Fatal(e)
		}
	}
	out := f.service.WatchForResult(context.Background(), WatchRequest{SessionID: row.ID, Provider: "fixture", CWD: f.ws.RootPath, OutPath: path, Timeout: time.Second, WaitingIdle: time.Second, StuckIdle: time.Minute})
	if out.Errored() || out.Raw == nil || *out.Raw != "[]" || out.SessionID == nil || *out.SessionID != row.ID {
		t.Fatalf("%+v", out)
	}
	if _, e := os.Stat(path); !os.IsNotExist(e) {
		t.Fatal("result not consumed", e)
	}
	out = f.service.WatchForResult(context.Background(), WatchRequest{SessionID: row.ID, Provider: "fixture", CWD: f.ws.RootPath, OutPath: path, Timeout: time.Second, WaitingIdle: time.Second, StuckIdle: time.Minute})
	if out.Reason != Exited && out.Reason != SessionGone {
		t.Fatal(out)
	}
}
func TestSourceRecoveryFinalInspectabilityAndLateStop(t *testing.T) {
	f := newManagedFixture(t, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	row, e := f.service.RunSessionTurn(ctx, f.ws, f.user, f.request("ready"))
	if e != nil {
		t.Fatal(e)
	}
	attempts := 0
	giveups := 0
	out := f.service.RunWithRecovery(ctx, 1, nil, func(context.Context) bool { giveups++; return true }, func(context.Context, uint32) RunOutcome {
		attempts++
		return RunOutcome{SessionID: &row.SessionID, Reason: Timeout}
	})
	if attempts != 1 || giveups != 0 || out.Reason != Timeout || !f.manager.IsLive(row.SessionID) {
		t.Fatal(attempts, giveups, out)
	}
	stopCtx, stop := context.WithCancel(context.Background())
	out = f.service.RunWithRecovery(stopCtx, 2, nil, nil, func(context.Context, uint32) RunOutcome {
		stop()
		return RunOutcome{SessionID: &row.SessionID, Raw: str("verified result")}
	})
	if out.Errored() || out.Raw == nil || *out.Raw != "verified result" {
		t.Fatal(out)
	}
	finalCtx, finalStop := context.WithCancel(context.Background())
	out = f.service.RunWithRecovery(finalCtx, 1, nil, nil, func(context.Context, uint32) RunOutcome {
		finalStop()
		return RunOutcome{SessionID: &row.SessionID, Reason: SessionGone}
	})
	if out.Reason != Stopped || f.manager.IsLive(row.SessionID) {
		t.Fatal(out)
	}
}

func TestSourceWatchWaitingResumedEdgesFromPrivatePTY(t *testing.T) {
	f := newManagedFixture(t, nil)
	dir := t.TempDir()
	wake := filepath.Join(dir, "wake")
	out := filepath.Join(dir, "result.json")
	provider := "fixture"
	script := "printf 'ready\\n'; while [ ! -f '" + wake + "' ]; do sleep 0.01; done; printf 'resumed\\n'; while [ ! -f '" + out + "' ]; do sleep 0.01; done; sleep 1"
	row, e := f.manager.Create(context.Background(), f.ws, f.user.ID, sessionmanager.CreateRequest{Kind: sessionmodel.Agent, Provider: &provider}, &pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", script}, CWD: &f.ws.RootPath})
	if e != nil {
		t.Fatal(e)
	}
	var states []WatchStatus
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	result := f.service.WatchForResult(ctx, WatchRequest{SessionID: row.ID, Provider: "fixture", OutPath: out, Timeout: 8 * time.Second, WaitingIdle: 2 * time.Second, StuckIdle: time.Minute, OnStatus: func(status WatchStatus) {
		states = append(states, status)
		path := wake
		bytes := []byte("wake")
		if status == WatchResumed {
			path = out
			bytes = []byte("[]")
		}
		if e := os.WriteFile(path, bytes, 0600); e != nil {
			t.Error(e)
		}
	}})
	if result.Errored() || result.Raw == nil || *result.Raw != "[]" || len(states) != 2 || states[0] != WatchWaiting || states[1] != WatchResumed {
		t.Fatal(result, states)
	}
}
