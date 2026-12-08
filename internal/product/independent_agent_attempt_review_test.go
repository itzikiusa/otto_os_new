package product

import (
	"context"
	"otto/internal/runcancel"
	"testing"
	"time"
)

func TestReviewPanickingStopInterruptJoinsDrainAndReleasesQueue(t *testing.T) {
	id := t.Name()
	owner, err := claimAgentAttempt(id)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	panicked := false
	func() {
		defer func() { panicked = recover() == "private interrupt panic" }()
		_, _ = stopAgentAttempt(ctx, runcancel.New(), id, func(context.Context) { panic("private interrupt panic") })
	}()
	if !panicked {
		t.Fatal("interrupt panic not observed")
	}
	owner.Close()
	next, err := claimAgentAttempt(id)
	if err != nil {
		t.Fatal("unwound Stop retained a queued or granted owner", err)
	}
	next.Close()
}
