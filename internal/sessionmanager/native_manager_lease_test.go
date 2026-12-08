//go:build (darwin || linux) && cgo

package sessionmanager

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/core"
)

func TestManagerNativeQueuedTurnIsRevokedByRealRoomDriverChange(t *testing.T) {
	m, _, _, ws := fixture(t)
	m.options.Isolated = true
	spec, path := nativeThreadCommand(t, ws, "")
	row := createNativeManagerRow(t, m, ws, spec, `{"agent_transport":"codex_app_server"}`)
	_ = attachNativeThread(t, m, row.ID)
	if e := m.BeginRoomAuthority(context.Background(), row.ID, "native-room", "owner", "owner"); e != nil {
		t.Fatal(e)
	}
	epoch := nativeThreadEpoch(t, m, row.ID)
	a, e := m.nativeAdmission(context.Background(), row.ID, "owner", false, epoch, func(context.Context) error { return nil }, nil)
	if e != nil {
		t.Fatal(e)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unblock()
	first := make(chan error, 1)
	go func() {
		first <- a.client.CallChecked(context.Background(), "config/read", map[string]any{"includeLayers": false}, nil, func(ctx context.Context) (func(), error) {
			close(entered)
			select {
			case <-release:
				return func() {}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		})
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("actual native writer did not pause before queued turn")
	}
	turn := requireNativeTurnController(t, m)
	done := make(chan error, 1)
	go func() {
		_, e := turn.HumanStartNativeTurnChecked(context.Background(), row.ID, "owner", false, epoch, "must remain a draft", func(context.Context) error { return nil })
		done <- e
	}()
	eventually(t, "typed turn never entered dispatch admission", func() bool {
		n, e := m.repo.NativeState(context.Background(), row.ID)
		return e == nil && n.Phase == "dispatching"
	})
	guest := "guest"
	if _, e = m.SetRoomDriver(context.Background(), row.ID, "native-room", &guest); e != nil {
		t.Fatal(e)
	}
	unblock()
	if e = <-first; e != nil {
		t.Fatal(e)
	}
	select {
	case e = <-done:
		nativeThreadErrorKind(t, e, core.Forbidden)
	case <-time.After(3 * time.Second):
		t.Fatal("revoked native turn did not settle")
	}
	log := nativeThreadLog(t, path)
	if len(log.Requests) != 2 || log.Requests[1].Method != "config/read" {
		t.Fatalf("revoked queued turn reached actual native peer: %+v", log.Requests)
	}
	n, e := m.repo.NativeState(context.Background(), row.ID)
	if e != nil || n.Phase != "idle" || !m.IsLive(row.ID) {
		t.Fatalf("prewrite room revocation destroyed acknowledged thread: %+v %v", n, e)
	}
}

func TestManagerNativeWriteLeaseHoldsRoomAuthorityUntilPhysicalWrite(t *testing.T) {
	m, _, _, ws := fixture(t)
	m.options.Isolated = true
	spec, path := nativeThreadCommand(t, ws, "")
	row := createNativeManagerRow(t, m, ws, spec, `{"agent_transport":"codex_app_server"}`)
	_ = attachNativeThread(t, m, row.ID)
	if e := m.BeginRoomAuthority(context.Background(), row.ID, "native-room", "owner", "owner"); e != nil {
		t.Fatal(e)
	}
	a, e := m.nativeAdmission(context.Background(), row.ID, "owner", false, nativeThreadEpoch(t, m, row.ID), func(context.Context) error { return nil }, nil)
	if e != nil {
		t.Fatal(e)
	}
	acquired, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	call := make(chan error, 1)
	go func() {
		call <- a.client.CallChecked(context.Background(), "config/read", map[string]any{"includeLayers": false}, nil, func(ctx context.Context) (func(), error) {
			lease, e := a.acquire(ctx)
			if e != nil {
				return nil, e
			}
			close(acquired)
			select {
			case <-release:
				return lease, nil
			case <-ctx.Done():
				lease()
				return nil, ctx.Err()
			}
		})
	}()
	select {
	case <-acquired:
	case <-time.After(time.Second):
		t.Fatal("actual manager authority lease was not acquired on the real writer")
	}
	changed := make(chan error, 1)
	started := make(chan struct{})
	go func() {
		close(started)
		guest := "guest"
		_, e := m.SetRoomDriver(context.Background(), row.ID, "native-room", &guest)
		changed <- e
	}()
	<-started
	select {
	case e = <-changed:
		t.Fatalf("room authority changed while a manager write lease was still held: %v", e)
	case <-time.After(100 * time.Millisecond):
	}
	unblock()
	if e = <-call; e != nil {
		t.Fatal(e)
	}
	select {
	case e = <-changed:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("physical write did not release manager authority")
	}
	e = a.client.CallChecked(context.Background(), "config/read", map[string]any{"includeLayers": false}, nil, a.acquire)
	nativeThreadErrorKind(t, e, core.Forbidden)
	if len(nativeThreadLog(t, path).Requests) != 2 {
		t.Fatal("stale manager authority survived the completed room-driver change")
	}
}

func TestManagerNativeCloseCancelsLeaseWaitingForControlMutex(t *testing.T) {
	m, _, _, ws := fixture(t)
	m.options.Isolated = true
	spec, path := nativeThreadCommand(t, ws, "")
	row := createNativeManagerRow(t, m, ws, spec, `{"agent_transport":"codex_app_server"}`)
	_ = attachNativeThread(t, m, row.ID)
	entered := make(chan struct{})
	var checks atomic.Int32
	a, e := m.nativeAdmission(context.Background(), row.ID, "owner", false, nativeThreadEpoch(t, m, row.ID), func(context.Context) error {
		if checks.Add(1) == 2 {
			close(entered)
		}
		return nil
	}, nil)
	if e != nil {
		t.Fatal(e)
	}
	log := nativeThreadLog(t, path)
	a.slot.control.Lock()
	locked := true
	defer func() {
		if locked {
			a.slot.control.Unlock()
		}
	}()
	call := make(chan error, 1)
	go func() {
		call <- a.client.CallChecked(context.Background(), "config/read", map[string]any{"includeLayers": false}, nil, a.acquire)
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("manager writer did not attempt real reauthorization")
	}
	closed := make(chan error, 1)
	go func() { closed <- a.client.Close() }()
	select {
	case e = <-closed:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(2 * time.Second):
		// Release before failing so this negative case cannot strand the test child.
		a.slot.control.Unlock()
		locked = false
		select {
		case <-closed:
		case <-time.After(2 * time.Second):
			t.Fatal("client still failed to join after releasing test mutex")
		}
		t.Fatal("actual manager writer ignored lifetime cancellation while waiting for control mutex")
	}
	a.slot.control.Unlock()
	locked = false
	if e = <-call; e == nil {
		t.Fatal("canceled manager lease wrote native success")
	}
	assertNativeManagerChildReaped(t, log.PID)
	if len(nativeThreadLog(t, path).Requests) != 1 {
		t.Fatal("lifetime-canceled manager lease reached the native peer")
	}
}
