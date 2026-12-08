//go:build (darwin || linux) && cgo

package sessionmanager

import (
	"context"
	"runtime"
	"strings"
	"testing"
	"time"

	"otto/internal/pty"
)

// Real native input may wait for durable SQL admission. That wait must not
// occupy the global manager registry and prevent unrelated live PTY reads.
// The actual stdio peer, original Session and canonical Store writer are used.
func TestManagerNativeBusyWriterDoesNotPinUnrelatedPTYRegistry(t *testing.T) {
	m, ws := removedSlotFixture(t)
	m.options.Isolated = true
	unrelated := shell(t, m, ws, "while IFS= read -r line; do :; done")
	original := m.LiveHandle(unrelated.ID)
	if original == nil {
		t.Fatal("actual unrelated PTY fixture absent")
	}
	spec, path := nativeThreadCommand(t, ws, "")
	row := createNativeManagerRow(t, m, ws, spec, `{"agent_transport":"codex_app_server"}`)
	_ = attachNativeThread(t, m, row.ID)
	epoch := nativeThreadEpoch(t, m, row.ID)
	release := removedSlotBlockWriter(t, m)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, e := m.HumanStartNativeTurnChecked(ctx, row.ID, "owner", false, epoch, "durable queued native input", func(context.Context) error { return nil })
		done <- e
	}()
	defer func() {
		release()
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("owned native turn did not settle after SQL release")
		}
	}()
	// Wait for the actual operation to reach canonical SQL admission. Stack
	// observation is a synchronization barrier, not a sleep or latency guess.
	eventually(t, "real native turn did not reach occupied canonical writer", func() bool {
		buffer := make([]byte, 256*1024)
		count := runtime.Stack(buffer, true)
		for _, stack := range strings.Split(string(buffer[:count]), "\n\n") {
			if strings.Contains(stack, "sessionmanager.(*Manager).HumanStartNativeTurnChecked(") && (strings.Contains(stack, "state.(*Store).WithWrite(") || strings.Contains(stack, "state.(*Store).WithWriteScope(")) {
				return true
			}
		}
		return false
	})
	n, e := m.repo.NativeState(context.Background(), row.ID)
	if e != nil || n.Phase != "idle" {
		t.Fatal("queued durable input changed persisted control before writer admission", n, e)
	}
	if len(nativeThreadLog(t, path).Requests) != 1 {
		t.Fatal("SQL-blocked native input reached actual peer before durable dispatch admission")
	}
	read := make(chan *pty.Handle, 1)
	go func() { read <- m.LiveHandle(unrelated.ID) }()
	select {
	case handle := <-read:
		if handle != original {
			t.Fatal("unrelated PTY generation changed while native SQL queued")
		}
	case <-time.After(time.Second):
		t.Fatal("native durable SQL wait held global Manager.mu and pinned unrelated PTY registry")
	}
	release()
	select {
	case e = <-done:
		// The deferred join must not consume the same completed operation twice.
		done <- e
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("durable native dispatch did not resume after writer release")
	}
	log := nativeThreadLog(t, path)
	if len(log.Requests) != 2 || log.Requests[1].Method != "turn/start" {
		t.Fatal("queued native input was lost, duplicated, or routed outside existing stdio owner", log.Requests)
	}
	if m.LiveHandle(unrelated.ID) != original {
		t.Fatal("native SQL completion changed unrelated PTY generation")
	}
}
