package daemon

import (
	"context"
	"database/sql"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func TestMountedSavedQueueRestoresOnlyTypedEditSettings(t *testing.T) {
	f := mountSavedQueueFixture(t, nil)
	const queue = `[
		{"id":"edit/pdf","created_at":"2025-12-01T00:00:00Z","req":{"text":"restore configuration","model":"fixture-model",
		 "effort":"high","access_mode":"auto-accept-edits","fresh_context":false,"plan":true,"provider":"fixture-managed-provider",
		 "account_id":"fixture-private-account","network_profile_id":"fixture-private-network","stop_background":true,"delivery":"steer"}},
		{"id":"old","created_at":"2025-12-01T00:00:01Z","req":{"text":"older options omitted"}},
		{"id":"bad","created_at":"2025-12-01T00:00:02Z","req":{"text":"preserve the older draft","model":["wrong type"]}},
		{"id":"unknown","created_at":"2025-12-01T00:00:03Z","req":{"text":"keep available settings","access_mode":"future-mode","plan":false}}
	]`
	if err := f.store.WithWrite(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE agent_runtime_entities SET payload_json=? WHERE session_id='queue' AND kind='queue' AND entity_id='queue'`, queue)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	settings := map[string]any{"model": "fixture-model", "effort": "high", "access_mode": "auto-accept-edits", "fresh_context": false, "plan": true}
	for _, tc := range []struct {
		id   string
		want map[string]any
	}{
		{"edit%2Fpdf", map[string]any{"ok": true, "text": "restore configuration", "settings": settings}},
		{"old", map[string]any{"ok": true, "text": "older options omitted"}},
		{"bad", map[string]any{"ok": true, "text": "preserve the older draft"}},
		{"unknown", map[string]any{"ok": true, "text": "keep available settings", "settings": map[string]any{"plan": false}}},
	} {
		response := call(t, f.router, http.MethodDelete, mountedSavedQueueThread+"/queue/"+tc.id, "", f.owner, nil)
		status(t, response, http.StatusOK)
		if body := jsonBody(t, response); !reflect.DeepEqual(body, tc.want) {
			t.Fatalf("%s changed the typed draft response: %#v", tc.id, body)
		}
	}
	assertMountedSavedQueue(t, f, "[]", 504, 504, 504, 4)
	history := call(t, f.router, http.MethodGet, mountedSavedQueueThread+"/events?after_sequence=500", "", f.owner, nil)
	status(t, history, http.StatusOK)
	for _, private := range []string{"fixture-model", "fixture-managed-provider", "fixture-private-account", "fixture-private-network", "future-mode", `"settings":`} {
		if strings.Contains(history.Body.String(), private) {
			t.Fatal("queue event exposed private execution settings")
		}
	}
}
