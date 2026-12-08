package bridge

import (
	"errors"
	"testing"
)

func TestCurrentWindowLabelRefreshesQueuedReparentAndRejectsRevokedGeneration(t *testing.T) {
	tr, frame := localFixture(t, Services{})
	caller, err := tr.caller(frame)
	if err != nil {
		t.Fatal(err)
	}
	if caller.WindowLabel() != "main" {
		t.Fatal(caller.WindowLabel())
	}
	if err = tr.ReparentView(frame.ViewID, frame.Generation, "otto-pane-window-main"); err != nil {
		t.Fatal(err)
	}
	current, err := caller.CurrentWindowLabel()
	if err != nil || current != "otto-pane-window-main" {
		t.Fatal(current, err)
	}
	if caller.WindowLabel() != "main" || caller.Label() != "main" {
		t.Fatal("snapshot/storage identity mutated")
	}
	tr.DetachView(frame.ViewID, frame.Generation)
	if _, err = caller.CurrentWindowLabel(); !errors.Is(err, ErrUnauthorized) {
		t.Fatal(err)
	}
	if _, err = (Caller{}).CurrentWindowLabel(); !errors.Is(err, ErrUnauthorized) {
		t.Fatal(err)
	}
}
