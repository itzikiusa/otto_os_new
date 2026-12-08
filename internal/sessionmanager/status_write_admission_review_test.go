//go:build (darwin || linux) && cgo

package sessionmanager

import (
	"context"
	"runtime"
	"strings"
	"testing"
	"time"

	"otto/internal/sessionmodel"
)

// The frozen Remove/restart preservation case already exposed the defect.
// This companion drives the real owned observer deterministically into its
// transition while the canonical shared writer is occupied. Original tests and
// their timeouts remain unchanged.
func TestStatusObserverBusyWriterCannotPinRemoveLifecycle(t *testing.T) {
	m, ws := removedSlotFixture(t)
	ticks := make(chan time.Time, 1)
	m.options.statusTickSource = ticks
	row := shell(t, m, ws, "while IFS= read -r line; do :; done")
	handle := m.LiveHandle(row.ID)
	slot := m.inputSlot(row.ID)
	var prior sessionmodel.Status
	eventually(t, "initial actual observer transition did not settle", func() bool {
		r, e := m.repo.Get(context.Background(), row.ID)
		if e == nil {
			prior = r.Status
		}
		return e == nil && r.Status != sessionmodel.Running
	})
	slot.lifecycle.Lock()
	slot.lifecycle.Unlock()
	release := removedSlotBlockWriter(t, m)
	removed := make(chan error, 1)
	started := false
	defer func() {
		release()
		if started {
			select {
			case <-removed:
			case <-time.After(5 * time.Second):
				t.Error("owned removal failed to join")
			}
		}
	}()
	next := handle.LastOutputAt()
	if prior == sessionmodel.Working {
		next = next.Add(workingWindow + time.Second)
	}
	ticks <- next
	// Before the fix the observer waits on SQL while holding lifecycle. With
	// nonblocking admission it must consume this observational tick and retry a
	// later one, so the same real loop remains available without publishing it.
	eventually(t, "observer neither entered SQL admission nor consumed the injected tick", func() bool {
		if len(ticks) != 0 {
			return false
		}
		buffer := make([]byte, 128*1024)
		n := runtime.Stack(buffer, true)
		for _, stack := range strings.Split(string(buffer[:n]), "\n\n") {
			if !strings.Contains(stack, "sessionmanager.(*Manager).statusTicks(") {
				continue
			}
			if strings.Contains(stack, "sessionmanager.(*Manager).statusTick(") && strings.Contains(stack, "state.(*Store).WithWrite(") {
				return true
			}
			if !strings.Contains(stack, "sessionmanager.(*Manager).statusTick(") && strings.Contains(stack, "[select]") {
				return true
			}
		}
		return false
	})
	// The fixture's held writer still prevents row deletion until after detach.
	current, e := m.repo.Get(context.Background(), row.ID)
	if e != nil || current.Status != prior {
		t.Fatal("busy observational tick published a premature transition", current, e)
	}
	started = true
	go func() { removed <- m.Remove(context.Background(), row.ID) }()
	eventually(t, "observational SQL writer contention pinned Remove lifecycle", func() bool { return m.LiveHandle(row.ID) == nil })
	release()
	select {
	case e := <-removed:
		started = false
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Remove did not join after writer release")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, e := handle.Wait(ctx); e != nil {
		t.Fatal(e)
	}
}
