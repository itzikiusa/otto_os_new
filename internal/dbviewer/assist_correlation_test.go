package dbviewer

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/identity"
)

func TestAssistCorrelationOpaqueByteBoundary(t *testing.T) {
	for _, value := range []string{"", " ", "request-A", strings.Repeat("a", 128), strings.Repeat("é", 64)} {
		got, err := assistRequestCorrelation(&value)
		if err != nil || got != value {
			t.Fatalf("opaque correlation changed: %q %q %v", value, got, err)
		}
	}
	if got, err := assistRequestCorrelation(nil); got != "" || err != nil {
		t.Fatal(got, err)
	}
	for _, value := range []string{strings.Repeat("a", 129), strings.Repeat("é", 65)} {
		_, err := assistRequestCorrelation(&value)
		assertErrorKind(t, err, core.Invalid, "client_request_id")
		// A zero-dependency assistant would panic if admission or other work began.
		_, err = (&Assistant{}).Turn(context.Background(), "unused", identity.User{}, AssistRequest{ClientRequestID: &value})
		assertErrorKind(t, err, core.Invalid, "client_request_id")
	}
}

func TestAssistCorrelationLegacyAndOptionalResponseWire(t *testing.T) {
	legacy := AssistResponse{AssistID: "a", SessionID: "s", SQL: "select 1", Note: "note"}
	raw, err := json.Marshal(legacy)
	if err != nil || string(raw) != `{"assist_id":"a","session_id":"s","sql":"select 1","note":"note"}` {
		t.Fatal(string(raw), err)
	}
	legacy.ClientRequestID = "turn-2"
	raw, err = json.Marshal(legacy)
	var fields map[string]any
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(raw, &fields); err != nil || fields["client_request_id"] != "turn-2" {
		t.Fatal(string(raw), err)
	}
}

func TestAssistCorrelationPublicationKeepsEachTurnValue(t *testing.T) {
	bus := mustValue(events.NewBus(8))
	defer bus.Close()
	sub := bus.Subscribe()
	defer sub.Close()
	a := &Assistant{o: AssistantOptions{Events: bus}}
	entry := assistEntry{workspaceID: "w", connectionID: "c"}
	// Same long-lived assist and connection, fresh correlation for each turn.
	a.publish(entry, "assist", "select 1", "first", "turn-1")
	a.publish(entry, "assist", "select 2", "second", "turn-2")
	a.publish(entry, "assist", "select 3", "legacy", "")
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	for _, want := range []string{"turn-1", "turn-2", ""} {
		event := mustValue(sub.Recv(ctx))
		got, ok := event.(events.DbAssistUpdated)
		if !ok || got.ClientRequestID != want {
			t.Fatal(event, want)
		}
	}
}

func TestAssistCorrelationRealManagedTurnAndResume(t *testing.T) {
	a, db, connection, bus := assistantFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	user := mustValue(identity.New(db.pool).Get(ctx, "alice"))
	sub := bus.Subscribe()
	defer sub.Close()
	var assist *string
	for _, requestID := range []*string{testPtr("first-turn"), testPtr("resumed-turn"), nil} {
		response := mustValue(a.Turn(ctx, connection, user, AssistRequest{Question: "correlated question", Provider: testPtr("fixture"), AssistID: assist, ClientRequestID: requestID}))
		want := ""
		if requestID != nil {
			want = *requestID
		}
		if response.ClientRequestID != want {
			t.Fatal(response, want)
		}
		started := false
		var final *events.DbAssistUpdated
		// Turn joins its poller and publishes the final update before returning.
		// Drain the entire queued turn; an intermediate answer may equal final.
		for {
			event, err := sub.TryRecv()
			if err == events.ErrEmpty {
				break
			}
			mustOK(t, err)
			switch value := event.(type) {
			case events.DbAssistSessionStarted:
				if value.AssistID != response.AssistID || value.SessionID != response.SessionID || value.ClientRequestID != want {
					t.Fatal(value, response)
				}
				started = true
			case events.DbAssistUpdated:
				if value.AssistID != response.AssistID || value.ClientRequestID != want {
					t.Fatal(value, response)
				}
				if value.SQL == response.SQL && value.Note == response.Note && !started {
					t.Fatal("final answer preceded session-start notification")
				}
				last := value
				final = &last
			}
		}
		if !started || final == nil || final.SQL != response.SQL || final.Note != response.Note {
			t.Fatal("missing actual started/final update", response, final)
		}
		id := response.AssistID
		assist = &id
	}
	mustOK(t, a.CloseAssist(ctx, connection, *assist, user))
}

func TestAssistCorrelationConcurrentManagedTurnsSameConnection(t *testing.T) {
	a, db, connection, bus := assistantFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	user := mustValue(identity.New(db.pool).Get(ctx, "alice"))
	sub := bus.Subscribe()
	defer sub.Close()
	type result struct {
		nonce    string
		response AssistResponse
		err      error
	}
	done := make(chan result, 2)
	for _, nonce := range []string{"window-A", "window-B"} {
		go func(nonce string) {
			response, err := a.Turn(ctx, connection, user, AssistRequest{Question: "independent concurrent question", Provider: testPtr("fixture"), ClientRequestID: &nonce})
			done <- result{nonce, response, err}
		}(nonce)
	}
	responses := map[string]AssistResponse{}
	for range 2 {
		select {
		case got := <-done:
			mustOK(t, got.err)
			if got.response.ClientRequestID != got.nonce || got.response.AssistID == "" || got.response.SessionID == "" {
				t.Fatal(got)
			}
			responses[got.nonce] = got.response
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if len(responses) != 2 || responses["window-A"].AssistID == responses["window-B"].AssistID || responses["window-A"].SessionID == responses["window-B"].SessionID {
		t.Fatal("concurrent views did not retain independent real resources", responses)
	}
	started, updated := map[string]bool{}, map[string]bool{}
	for {
		event, err := sub.TryRecv()
		if err == events.ErrEmpty {
			break
		}
		mustOK(t, err)
		switch value := event.(type) {
		case events.DbAssistSessionStarted:
			want, ok := responses[value.ClientRequestID]
			if !ok || value.AssistID != want.AssistID || value.SessionID != want.SessionID || value.ConnectionID != connection || value.WorkspaceID != "w" {
				t.Fatal(value, responses)
			}
			started[value.ClientRequestID] = true
		case events.DbAssistUpdated:
			want, ok := responses[value.ClientRequestID]
			if !ok || value.AssistID != want.AssistID || value.ConnectionID != connection || value.WorkspaceID != "w" {
				t.Fatal(value, responses)
			}
			if value.SQL == want.SQL && value.Note == want.Note {
				updated[value.ClientRequestID] = true
			}
		}
	}
	for nonce, response := range responses {
		if !started[nonce] || !updated[nonce] {
			t.Fatal("missing correlated real managed events", nonce)
		}
		mustOK(t, a.CloseAssist(ctx, connection, response.AssistID, user))
	}
}
