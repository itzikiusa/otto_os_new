//go:build (darwin || linux) && cgo

package sessionmanager

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"testing"
	"time"

	"otto/internal/core"
	"otto/internal/pty"
)

func nativeFenceWaitSQL(t *testing.T, operation string) {
	t.Helper()
	eventually(t, "actual native operation did not reach occupied canonical writer", func() bool {
		buffer := make([]byte, 256*1024)
		count := runtime.Stack(buffer, true)
		for _, stack := range strings.Split(string(buffer[:count]), "\n\n") {
			if strings.Contains(stack, operation) && (strings.Contains(stack, "state.(*Store).WithWrite(") || strings.Contains(stack, "state.(*Store).WithWriteScope(")) {
				return true
			}
		}
		return false
	})
}
func nativeFenceRegistryRead(t *testing.T, m *Manager, id string, want *pty.Handle) {
	t.Helper()
	read := make(chan *pty.Handle, 1)
	go func() { read <- m.LiveHandle(id) }()
	select {
	case h := <-read:
		if h != want {
			t.Fatal("unrelated actual PTY generation changed")
		}
	case <-time.After(time.Second):
		t.Fatal("native persistence pinned unrelated global registry")
	}
}

func TestManagerNativeWriterFenceCanceledQueuedInputLeavesActualThreadIdle(t *testing.T) {
	m, ws := removedSlotFixture(t)
	m.options.Isolated = true
	other := shell(t, m, ws, "while IFS= read -r line; do :; done")
	handle := m.LiveHandle(other.ID)
	spec, path := nativeThreadCommand(t, ws, "")
	row := createNativeManagerRow(t, m, ws, spec, `{"agent_transport":"codex_app_server"}`)
	_ = attachNativeThread(t, m, row.ID)
	epoch := nativeThreadEpoch(t, m, row.ID)
	release := removedSlotBlockWriter(t, m)
	defer release()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, e := m.HumanStartNativeTurnChecked(ctx, row.ID, "owner", false, epoch, "canceled before persistence", func(context.Context) error { return nil })
		done <- e
	}()
	nativeFenceWaitSQL(t, "sessionmanager.(*Manager).HumanStartNativeTurnChecked(")
	nativeFenceRegistryRead(t, m, other.ID, handle)
	cancel()
	select {
	case e := <-done:
		if !errors.Is(e, context.Canceled) {
			t.Fatal("queued input lost cancellation cause", e)
		}
	case <-time.After(time.Second):
		t.Fatal("SQL admission ignored caller cancellation")
	}
	n, e := m.repo.NativeState(context.Background(), row.ID)
	if e != nil || n.Phase != "idle" || n.Epoch != epoch {
		t.Fatal("canceled queued input changed durable generation/phase", n, e)
	}
	if len(nativeThreadLog(t, path).Requests) != 1 {
		t.Fatal("canceled SQL-queued input reached actual peer")
	}
}

func TestManagerNativeWriterFenceIncomingReplayAndJournalDoNotPinRegistry(t *testing.T) {
	m, ws := removedSlotFixture(t)
	m.options.Isolated = true
	other := shell(t, m, ws, "while IFS= read -r line; do :; done")
	handle := m.LiveHandle(other.ID)
	spec, _ := nativeAttentionCommand(t, ws)
	row := createNativeManagerRow(t, m, ws, spec, `{"agent_transport":"codex_app_server"}`)
	_ = attachNativeThread(t, m, row.ID)
	if _, e := m.HumanStartNativeTurnChecked(context.Background(), row.ID, "owner", false, nativeThreadEpoch(t, m, row.ID), "actual complete before replay", func(context.Context) error { return nil }); e != nil {
		t.Fatal(e)
	}
	// Settle first actual terminal publication without using config/read: its
	// later new finalized item is the post-release cursor barrier below.
	eventually(t, "initial terminal journal did not settle", func() bool {
		var count int
		e := m.repo.Pool().Reader.QueryRow(`SELECT count(*) FROM session_native_notices WHERE session_id=? AND state='published'`, row.ID).Scan(&count)
		return e == nil && count == 1
	})
	before, e := m.NativeTranscript(context.Background(), row.ID)
	if e != nil {
		t.Fatal(e)
	}
	a, e := m.nativeAdmission(context.Background(), row.ID, "owner", false, nativeThreadEpoch(t, m, row.ID), func(context.Context) error { return nil }, nil)
	if e != nil {
		t.Fatal(e)
	}
	release := removedSlotBlockWriter(t, m)
	defer release()
	// Real peer emits terminal replay + a later finalized item before config ACK.
	if e = a.client.Call(context.Background(), "config/read", map[string]any{"includeLayers": false}, nil); e != nil {
		t.Fatal(e)
	}
	nativeFenceWaitSQL(t, "sessionmanager.(*Manager).reduceNativeMessage(")
	nativeFenceRegistryRead(t, m, other.ID, handle)
	release()
	// The peer’s first config/read finalizes a new item after terminal replay;
	// its persisted cursor proves both messages drained in order.
	eventually(t, "incoming replay/journal never drained after writer release", func() bool {
		v, e := m.NativeTranscript(context.Background(), row.ID)
		return e == nil && v.Cursor != before.Cursor
	})
	var notices int
	if e = m.repo.Pool().Reader.QueryRow(`SELECT count(*) FROM session_native_notices WHERE session_id=?`, row.ID).Scan(&notices); e != nil || notices != 1 {
		t.Fatal("replayed terminal changed original notice journal identity", notices, e)
	}
}

func TestManagerNativeWriterFenceSuspendAfterCloseDoesNotPinRegistry(t *testing.T) {
	m, ws := removedSlotFixture(t)
	m.options.Isolated = true
	other := shell(t, m, ws, "while IFS= read -r line; do :; done")
	handle := m.LiveHandle(other.ID)
	spec, path := nativeThreadCommand(t, ws, "")
	row := createNativeManagerRow(t, m, ws, spec, `{"agent_transport":"codex_app_server"}`)
	_ = attachNativeThread(t, m, row.ID)
	log := nativeThreadLog(t, path)
	release := removedSlotBlockWriter(t, m)
	done := make(chan error, 1)
	defer func() {
		release()
		select {
		case e := <-done:
			if e != nil {
				t.Error(e)
			}
		case <-time.After(5 * time.Second):
			t.Error("owned Suspend did not join")
		}
	}()
	go func() { done <- m.Suspend(context.Background(), row.ID) }()
	nativeFenceWaitSQL(t, "sessionmanager.closeNative(")
	nativeFenceRegistryRead(t, m, other.ID, handle)
	release()
	assertNativeManagerChildReaped(t, log.PID)
}

func TestManagerNativeWriterFenceRechecksReplacementAfterSQLAdmission(t *testing.T) {
	m, ws := removedSlotFixture(t)
	m.options.Isolated = true
	other := shell(t, m, ws, "while IFS= read -r line; do :; done")
	handle := m.LiveHandle(other.ID)
	spec, path := nativeThreadCommand(t, ws, "")
	row := createNativeManagerRow(t, m, ws, spec, `{"agent_transport":"codex_app_server"}`)
	_ = attachNativeThread(t, m, row.ID)
	epoch := nativeThreadEpoch(t, m, row.ID)
	m.mu.Lock()
	old := m.sessions[row.ID]
	generation := old.native
	m.mu.Unlock()
	defer closeNative(generation)
	release := removedSlotBlockWriter(t, m)
	defer release()
	done := make(chan error, 1)
	go func() {
		_, e := m.HumanStartNativeTurnChecked(context.Background(), row.ID, "owner", false, epoch, "must stay a draft after slot replacement", func(context.Context) error { return nil })
		done <- e
	}()
	nativeFenceWaitSQL(t, "sessionmanager.(*Manager).HumanStartNativeTurnChecked(")
	nativeFenceRegistryRead(t, m, other.ID, handle)
	m.mu.Lock()
	replacement := newSessionState(row.ID)
	replacement.durable = true
	m.sessions[row.ID] = replacement
	m.ingestTokens[row.ID] = "replacement-writer-token"
	m.mu.Unlock()
	release()
	select {
	case e := <-done:
		nativeThreadErrorKind(t, e, core.Conflict)
	case <-time.After(3 * time.Second):
		t.Fatal("stale SQL-queued native input did not settle")
	}
	if len(nativeThreadLog(t, path).Requests) != 1 {
		t.Fatal("retired queued input reached real native peer")
	}
	n, e := m.repo.NativeState(context.Background(), row.ID)
	if e != nil || n.Phase != "idle" {
		t.Fatal("stale queued input changed replacement durable state", n, e)
	}
	m.mu.Lock()
	same, token := m.sessions[row.ID] == replacement, m.ingestTokens[row.ID]
	m.mu.Unlock()
	if !same || token != "replacement-writer-token" {
		t.Fatal("stale operation retired replacement registry or credentials")
	}
}
