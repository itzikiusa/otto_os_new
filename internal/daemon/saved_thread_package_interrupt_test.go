//go:build darwin || linux

package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"otto/internal/codexapp"
)

func TestSavedCodexInterruptRequiresMatchingTerminal(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	incoming := make(chan codexapp.Message, 3)
	incoming <- codexapp.Message{Method: "turn/completed",
		Params: json.RawMessage(`{"threadId":"other-thread","turn":{"id":"owned-turn","status":"cancelled"}}`)}
	incoming <- codexapp.Message{Method: "turn/completed",
		Params: json.RawMessage(`{"threadId":"owned-thread","turn":{"id":"other-turn","status":"interrupted"}}`)}
	incoming <- codexapp.Message{Method: "turn/completed",
		Params: json.RawMessage(`{"threadId":"owned-thread","turn":{"id":"owned-turn","status":"interrupted"}}`)}
	text, err := waitPackageSavedCodex(ctx, incoming, "owned-thread", "owned-turn")
	if text != "" || !errors.Is(err, errSavedThreadTurnInterrupted) || !errors.Is(err, context.Canceled) || len(incoming) != 0 {
		t.Fatalf("unexpected confirmed terminal result %q, %v with %d frames left", text, err, len(incoming))
	}

	cancelled, stop := context.WithCancel(context.Background())
	stop()
	_, err = waitPackageSavedCodex(cancelled, make(chan codexapp.Message), "owned-thread", "owned-turn")
	if !errors.Is(err, context.Canceled) || errors.Is(err, errSavedThreadTurnInterrupted) {
		t.Fatalf("generic cancellation must not confirm the provider terminal: %v", err)
	}
}
