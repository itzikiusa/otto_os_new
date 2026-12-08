package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/events"
	"otto/internal/identity"
)

func TestMountedSavedQueuePublishesExclusiveCursorWithCurrentAuthority(t *testing.T) {
	ctx := context.Background()
	bus, err := events.NewBus(8)
	if err != nil {
		t.Fatal(err)
	}
	defer bus.Close()
	sub := bus.Subscribe()
	defer sub.Close()
	f := mountSavedQueueFixture(t, bus)

	const history = mountedSavedQueueThread + "/events?after_sequence="
	get := func(query string) map[string]any {
		t.Helper()
		w := call(t, f.router, http.MethodGet, history+query, "", f.owner, nil)
		status(t, w, http.StatusOK)
		for _, private := range []string{"iVBORw0KGgo=", "JVBERi0xLjcK", "cHJpdmF0ZS1zaWJsaW5n", "private execution model", "untouched <wake>", "queue-file"} {
			if strings.Contains(w.Body.String(), private) {
				t.Fatal("history exposed a private queue field")
			}
		}
		return jsonBody(t, w)
	}
	original := get("0&tail_turns=1&compact=true")
	before, _ := original["snapshot"].(map[string]any)
	dropped := map[string]any{"id": "edit/pdf", "text": "restore this draft", "attachments": float64(2),
		"created_at": "2025-12-01T00:00:00Z", "error": "fixture paused"}
	kept := map[string]any{"id": "keep", "text": "leave this queued", "attachments": float64(1), "created_at": "2025-12-01T00:00:01Z"}
	if original["kind"] != "snapshot" || original["snapshot_sequence"] != float64(500) ||
		!reflect.DeepEqual(before["queued_prompts"], []any{dropped, kept}) || before["turns"] == nil || before["turn_items"] == nil {
		t.Fatalf("unexpected predecessor queue projection: %#v", original)
	}
	status(t, call(t, f.router, http.MethodDelete, mountedSavedQueueURL, "", f.peer, nil), http.StatusForbidden)
	status(t, call(t, f.router, http.MethodDelete, mountedSavedQueueURL, "", "", nil), http.StatusUnauthorized)
	mcp, err := f.tokens.IssueMCPToken(ctx, "owner", nil)
	if err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.router, http.MethodDelete, mountedSavedQueueURL, "", mcp, nil), http.StatusForbidden)

	// Keep the outer Agents Edit cache warm while the durable grant is already
	// demoted. This models the committed-grant / pending-eviction interval.
	actor := identity.User{ID: "owner"}
	if capability, err := f.grants.CapabilityOf(ctx, actor, access.Agents); err != nil || capability != access.Edit {
		t.Fatalf("fixture did not cache Agents Edit: %v, %v", capability, err)
	}
	if err := f.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE user_feature_grants SET capability='view' WHERE user_id='owner' AND feature='agents'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if capability, err := f.grants.CapabilityOf(ctx, actor, access.Agents); err != nil || capability != access.Edit {
		t.Fatalf("fixture lost the stale Agents Edit cache before DELETE: %v, %v", capability, err)
	}
	status(t, call(t, f.router, http.MethodDelete, mountedSavedQueueURL, "", f.owner, nil), http.StatusForbidden)
	assertMountedSavedQueue(t, f, mountedSavedQueuePayload, 42, 500, 43, 0)
	if _, err := sub.TryRecv(); !errors.Is(err, events.ErrEmpty) {
		t.Fatalf("denied queue removal emitted an event: %v", err)
	}

	status(t, call(t, f.router, http.MethodDelete, mountedSavedQueueURL, "", f.admin, nil), http.StatusOK)
	deadline, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	frame, err := sub.Recv(deadline)
	if err != nil {
		t.Fatal(err)
	}
	event, ok := frame.(events.AgentRuntimeEvent)
	if !ok || event.SessionID != "queue" || event.OwnerID != "owner" || event.WorkspaceID != "shared" {
		t.Fatalf("queue event changed the persisted visibility subject: %#v", frame)
	}
	var wire map[string]any
	if err := json.Unmarshal(event.Event, &wire); err != nil {
		t.Fatal(err)
	}
	if wire["type"] != "queue.updated" || wire["session_id"] != "queue" || wire["sequence"] != float64(501) ||
		!reflect.DeepEqual(wire["queued_prompts"], []any{kept}) {
		t.Fatalf("incorrect event or private queue content: %#v", wire)
	}
	if result := get("500"); result["kind"] != "events" || result["last_sequence"] != float64(501) ||
		!reflect.DeepEqual(result["events"], []any{wire}) {
		t.Fatalf("exclusive cursor did not return the committed event once: %#v", result)
	}
	if result := get("501"); result["kind"] != "events" || result["last_sequence"] != float64(501) ||
		!reflect.DeepEqual(result["events"], []any{}) {
		t.Fatalf("cursor at the committed event repeated it: %#v", result)
	}
	for _, query := range []string{"0&tail_turns=1&compact=true", "499"} {
		result := get(query)
		snapshot, _ := result["snapshot"].(map[string]any)
		if result["kind"] != "snapshot" || result["snapshot_sequence"] != float64(501) ||
			!reflect.DeepEqual(snapshot["queued_prompts"], []any{kept}) || !reflect.DeepEqual(snapshot["turns"], before["turns"]) ||
			!reflect.DeepEqual(snapshot["turn_items"], before["turn_items"]) {
			t.Fatalf("%s did not recover the queue and preserve the historical transcript: %#v", query, result)
		}
	}
	status(t, call(t, f.router, http.MethodGet, history+"500", "", f.peer, nil), http.StatusForbidden)
	if _, err := sub.TryRecv(); !errors.Is(err, events.ErrEmpty) {
		t.Fatalf("queue removal emitted more than one event: %v", err)
	}
}
