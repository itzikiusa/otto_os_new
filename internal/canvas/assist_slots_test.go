package canvas

import (
	"otto/internal/agentrun"
	"testing"
)

// The Canvas runtime will use these existing shared slots. Test the original
// Canvas assertions directly without introducing another private slot registry.
func TestSourceSceneBusySlotIsExclusiveAndReleasedOnClose(t *testing.T) {
	var slots agentrun.AssistSlots
	claim := slots.Claim("scene-busy-test")
	if claim == nil {
		t.Fatal("first claim")
	}
	if slots.Claim("scene-busy-test") != nil {
		t.Fatal("second concurrent claim admitted")
	}
	claim.Close()
	next := slots.Claim("scene-busy-test")
	if next == nil {
		t.Fatal("claim was not released")
	}
	next.Close()
}
func TestSourceStopFlagsOnlyRunningTurn(t *testing.T) {
	var slots agentrun.AssistSlots
	id := "scene-stop-test"
	if slots.Stop(id) {
		t.Fatal("nothing running")
	}
	claim := slots.Claim(id)
	if claim == nil {
		t.Fatal("claim")
	}
	if claim.Stopped() {
		t.Fatal("new turn initially stopped")
	}
	if !slots.Stop(id) || !claim.Stopped() {
		t.Fatal("running turn missed stop")
	}
	if slots.Stop("other-scene") {
		t.Fatal("stopped unrelated scene")
	}
	claim.Close()
	next := slots.Claim(id)
	if next == nil {
		t.Fatal("re-claim")
	}
	defer next.Close()
	if next.Stopped() {
		t.Fatal("new turn inherited stop")
	}
}
