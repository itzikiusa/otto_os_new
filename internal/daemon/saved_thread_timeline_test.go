//go:build darwin && arm64

package daemon

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/state"
)

func TestMountedSavedThreadWorkerTimeline(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	id := filepath.Join(root, "otto.db")
	ledger := seedSavedWorkerContinuation(t, id, root)
	store, err := state.OpenExistingProfile(ctx, id, state.ExistingRelease0710)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	const thread = "retained"
	const stamp = "2025-12-01T00:00:00Z"
	// The last turn is the exclusive boundary. The first turn is too large
	// for the requested window in combination with its following turn.
	err = store.WithWrite(ctx, func(tx *sql.Tx) error {
		const put = `INSERT INTO agent_runtime_entities(session_id,kind,entity_id,sequence,payload_json) VALUES (?,?,?,?,?)`
		big := strings.Repeat("x", 10000)
		_, err := tx.ExecContext(ctx, `UPDATE agent_runtime_entities SET payload_json=json_set(payload_json,'$.text',?)
			WHERE session_id='retained' AND kind='turn_item' AND entity_id='old-item'`, big)
		if err != nil {
			return err
		}
		for _, spec := range []struct {
			id    string
			ord   int
			reply string
		}{{"middle-turn", 2, "retained middle private reply"}, {"newest-turn", 3, "retained newest private reply"}} {
			raw, _ := json.Marshal(map[string]any{"id": spec.id, "ordinal": spec.ord, "status": "completed"})
			if _, err := tx.ExecContext(ctx, put, thread, "turn", spec.id, 40+spec.ord*2, string(raw)); err != nil {
				return err
			}
			raw, _ = json.Marshal(map[string]any{"id": spec.id + "-item", "turn_id": spec.id, "ordinal": spec.ord,
				"type": "assistant_message", "status": "completed", "text": spec.reply, "updated_at": stamp})
			if _, err := tx.ExecContext(ctx, put, thread, "turn_item", spec.id+"-item", 41+spec.ord*2, string(raw)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	tokens, grants := auth.New(store), access.NewGrantsRepo(store)
	owner, err := tokens.Issue(ctx, "owner")
	if err != nil {
		t.Fatal(err)
	}
	other, err := tokens.Issue(ctx, "other")
	if err != nil {
		t.Fatal(err)
	}
	const path = "/api/v1/runtime-sessions/retained/events"
	const older = path + "?before_turn_ordinal=3&limit_turns=5&max_lines=100&compact=true"

	native := newRouter()
	mountSavedClosedThreads(native, store, tokens, grants)
	want := call(t, native, http.MethodGet, older, "", owner, nil)
	status(t, want, http.StatusOK)
	if !strings.Contains(want.Body.String(), "retained middle private reply") ||
		strings.Contains(want.Body.String(), "retained newest private reply") {
		t.Fatal("the native reference did not select the intended ordinary page")
	}
	const exact = `{"turns":[1],"items":[{"index":1}],"requests":[],"plans":[],"keep_metadata":false,"oldest_turn":2,"older_turns":1}`
	const forged = `{"turns":[2],"items":[{"index":2}],"requests":[],"plans":[],"keep_metadata":false,"oldest_turn":3,"older_turns":2}`
	const overwide = `{"turns":[0,1],"items":[{"index":0},{"index":1}],"requests":[],"plans":[],"keep_metadata":false,"oldest_turn":1,"older_turns":0}`
	for _, arm := range []struct {
		name, reply string
		revoke      bool
	}{
		{"selected", exact, false},
		{"older worker decline", "", false},
		{"forged exclusive cursor", forged, false},
		{"overwide suffix", overwide, false},
		{"membership revoked while waiting", exact, true},
	} {
		t.Run(arm.name, func(t *testing.T) {
			attempts := 0
			planned := newRouter()
			mountSavedClosedThreads(planned, store, tokens, grants, savedThreadMountOptions{timeline: func(ctx context.Context, frame []byte) (json.RawMessage, error) {
				attempts++
				for _, private := range []string{"retained", "old-turn", "middle-turn", "newest-turn", "old-item", "owner", "workspace"} {
					if bytes.Contains(frame, []byte(private)) {
						t.Fatalf("timeline frame leaked %q", private)
					}
				}
				var packet map[string]json.RawMessage
				if err := json.Unmarshal(frame, &packet); err != nil || packet["history_timeline"] == nil || len(packet) != 1 {
					t.Fatal("unexpected timeline worker input")
				}
				if arm.revoke {
					err := store.WithWrite(ctx, func(tx *sql.Tx) error {
						_, err := tx.ExecContext(ctx, "DELETE FROM workspace_members WHERE workspace_id='ws' AND user_id='owner'")
						return err
					})
					if err != nil {
						t.Fatal(err)
					}
				}
				if arm.reply == "" {
					return nil, errors.New("invalid worker request")
				}
				return json.RawMessage(arm.reply), nil
			}})
			status(t, call(t, planned, http.MethodGet, older, "", other, nil), http.StatusForbidden)
			status(t, call(t, planned, http.MethodGet, path+"?after_sequence=500&tail_turns=1", "", owner, nil), http.StatusOK)
			if attempts != 0 {
				t.Fatal("denied or at-cursor read reached the worker")
			}
			got := call(t, planned, http.MethodGet, older, "", owner, nil)
			if attempts != 1 {
				t.Fatalf("ordinary authorized route dispatched %d timeline requests", attempts)
			}
			if arm.revoke {
				status(t, got, http.StatusForbidden)
				if strings.Contains(got.Body.String(), "retained middle") {
					t.Fatal("newly revoked actor received cached private rows")
				}
				return
			}
			status(t, got, http.StatusOK)
			if !bytes.Equal(got.Body.Bytes(), want.Body.Bytes()) {
				t.Fatal("ordinary timeline changed the native response bytes")
			}
		})
	}
	if mcpReleaseLedgerWitness(t, store.Reader) != ledger {
		t.Fatal("timeline negotiation changed the release ledger")
	}
}
