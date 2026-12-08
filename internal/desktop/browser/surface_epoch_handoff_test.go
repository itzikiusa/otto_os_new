package browser

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"otto/internal/desktop/bridge"
	"otto/internal/desktop/nativebridge"
)

type surfaceEpochCapture struct {
	revision, epoch string
	activation      func() error
	inactiveAtEntry bool
}

// Capture only the tokens and guard actually lent to the native provider.
// The provider has no access to the registry or a getter for its latest epoch.
type surfaceEpochPlatform struct {
	*surfacePlatform
	captures chan surfaceEpochCapture
}

func (p *surfaceEpochPlatform) surfaceTransition(ctx context.Context, view nativebridge.NativeView, document bridge.EventTarget, lifetime, revision, desired, epoch, selected string, rect *Rect, guard, activation func() error) (json.RawMessage, error) {
	if desired == "resumed" {
		p.captures <- surfaceEpochCapture{revision, epoch, activation, activation != nil && activation() != nil}
		// The actual joined-resolver fixture retains ACK after callback return.
		p.commandEntries.Add(1)
	}
	return p.surfacePlatform.surfaceTransition(ctx, view, document, lifetime, revision, desired, epoch, selected, rect, guard, activation)
}

func captureSurfaceEpoch(t *testing.T, p *surfaceEpochPlatform) surfaceEpochCapture {
	t.Helper()
	select {
	case captured := <-p.captures:
		if captured.epoch == "" || captured.activation == nil || !captured.inactiveAtEntry {
			t.Fatal("native provider did not receive an original inactive resume epoch")
		}
		return captured
	case <-time.After(time.Second):
		t.Fatal("native provider never received its original resume epoch")
		return surfaceEpochCapture{}
	}
}

func TestSurfaceResumeLendsOriginalEpochBeforeACKAndNeverRenewsItsActivationGuard(t *testing.T) {
	f := newSurfaceFixture(t, true)
	p := &surfaceEpochPlatform{surfacePlatform: f.platform, captures: make(chan surfaceEpochCapture, 4)}
	f.backend.platform = p
	lifetime := f.begin("epoch-handoff")
	gate := f.gate()
	f.resolver.mu.Lock()
	f.resolver.ackGate = gate
	f.resolver.mu.Unlock()
	resuming := f.start("browser_surface_transition", transitionArgs("resume", lifetime, "1", "resumed"))
	first := captureSurfaceEpoch(t, p)
	select {
	case <-gate.entered:
	case <-time.After(time.Second):
		t.Fatal("original transition ACK was not retained")
	}
	if first.revision != "1" || first.activation() == nil {
		t.Fatal("pending native callback acquired event activation before original ACK")
	}
	gate.open()
	reply := f.await(resuming)
	if reply.err != nil {
		t.Fatal(reply.err)
	}
	var receipt surfaceReceipt
	if err := json.Unmarshal(reply.raw, &receipt); err != nil || receipt.Epoch == nil || *receipt.Epoch != first.epoch {
		t.Fatalf("receipt replaced the original native epoch: %s %v", reply.raw, err)
	}
	if err := first.activation(); err != nil {
		t.Fatal("original epoch did not activate after ACK and inventory", err)
	}
	f.transition("park", lifetime, "2", "parked", false)
	if first.activation() == nil {
		t.Fatal("park left the original native event guard active")
	}
	third := f.transition("resume-again", lifetime, "3", "resumed", false)
	second := captureSurfaceEpoch(t, p)
	if second.revision != "3" || second.epoch == first.epoch || *third.Epoch != second.epoch || second.activation() != nil {
		t.Fatal("second native resume did not receive its own original epoch")
	}
	if first.activation() == nil {
		t.Fatal("a later resume renewed an old captured native event guard")
	}
}

func TestSurfaceFailedResumeNeverActivatesItsPreallocatedNativeEpoch(t *testing.T) {
	f := newSurfaceFixture(t, true)
	p := &surfaceEpochPlatform{surfacePlatform: f.platform, captures: make(chan surfaceEpochCapture, 4)}
	f.backend.platform = p
	lifetime := f.begin("failed-epoch")
	args := transitionArgs("missing-retained-tab", lifetime, "1", "resumed")
	args["selectedTab"] = "missing"
	args["rect"] = Rect{1, 2, 300, 200}
	if raw, err := f.dispatch("browser_surface_transition", args); err == nil {
		t.Fatal("missing retained native tab produced resume proof", string(raw))
	}
	failed := captureSurfaceEpoch(t, p)
	if failed.activation() == nil {
		t.Fatal("failed resume activated its native event epoch")
	}
	success := f.transition("fresh-resume", lifetime, "2", "resumed", false)
	fresh := captureSurfaceEpoch(t, p)
	if *success.Epoch != fresh.epoch || fresh.epoch == failed.epoch || fresh.activation() != nil {
		t.Fatal("new successful resume failed original epoch handoff")
	}
	if failed.activation() == nil {
		t.Fatal("successful replacement revived the failed original epoch")
	}
}
