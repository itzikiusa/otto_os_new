package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"reflect"
	"testing"

	"otto/internal/state"
	"otto/internal/workspaces"
)

func TestMountedRewriteSavedThreadReadOnlyInventory(t *testing.T) {
	ctx := context.Background()
	f := integrated(t, func(_ *state.Store, options *BootOptions) {
		options.Browser = privateBrowserAdapters(t)
	})
	var migrated bool
	if err := f.store.Reader.QueryRow(`SELECT success FROM _sqlx_migrations WHERE version=262`).Scan(&migrated); err != nil || !migrated || f.store.IsExistingRelease() {
		t.Fatalf("expected a fresh Go rewrite profile with migration 0262: %v", err)
	}
	owner, ownerToken := seedAccount(t, f, "rewrite-thread-owner", false)
	outsider, outsiderToken := seedAccount(t, f, "rewrite-thread-outsider", false)
	workspace, err := workspaces.New(f.store).Create(ctx, "Private saved thread", t.TempDir(), owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	const id = "rewrite-saved"
	const childID = "rewrite-unmarked-child"
	const native = "rewrite-native-key"
	const title = "Original saved rewrite Thread"
	const savedTurn = `{"id":"rewrite-turn","ordinal":1,"status":"completed","started_at":null,"completed_at":null}`
	const savedItem = `{"id":"rewrite-answer","ordinal":1,"turn_id":"rewrite-turn","status":"completed","type":"assistant_message","text":"Original saved answer"}`
	if err := f.store.WithWrite(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO user_feature_grants(user_id,feature,capability)
			VALUES (?,'agents','edit'),(?,'agents','view')`, owner.ID, outsider.ID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO agent_runtime_sessions
			(id,workspace_id,provider,title,cwd,native_thread_id,closed,created_by,created_at,last_active_at,last_seq,seq_reserved)
			VALUES (?,?,'codex',?,?,?,1,?,'2025-12-01T00:00:00Z','2025-12-01T00:00:00Z',12,12)`,
			id, workspace.ID, title, workspace.RootPath, native, owner.ID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO agent_runtime_sessions
			(id,workspace_id,provider,title,cwd,parent_id,closed,created_by,created_at,last_active_at)
			VALUES (?,?,'codex','Unmarked linked child',?,?,0,?,'2025-12-01T00:00:00Z','2025-12-01T00:00:00Z')`,
			childID, workspace.ID, workspace.RootPath, id, owner.ID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO agent_runtime_entities(session_id,kind,entity_id,sequence,payload_json)
			VALUES (?,'turn','rewrite-turn',11,?),(?,'turn_item','rewrite-answer',12,?)`, id, savedTurn, id, savedItem)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	handler := f.app.handler
	const global = "/api/v1/runtime-sessions"
	const detail = global + "/" + id
	const history = detail + "/events?after_sequence=0"
	scoped := "/api/v1/workspaces/" + workspace.ID + "/runtime-sessions"
	rowResponse := call(t, handler, http.MethodGet, detail, "", ownerToken, nil)
	status(t, rowResponse, http.StatusOK)
	row := jsonBody(t, rowResponse)
	if row["id"] != id || row["workspace_id"] != workspace.ID || row["created_by"] != owner.ID ||
		row["title"] != title || row["native_thread_id"] != native || row["status"] != "closed" || row["last_sequence"] != float64(12) {
		t.Fatalf("rewrite detail changed the stored row: %#v", row)
	}
	for _, route := range []string{global, scoped} {
		response := call(t, handler, http.MethodGet, route, "", ownerToken, nil)
		status(t, response, http.StatusOK)
		var rows []map[string]any
		if err := json.Unmarshal(response.Body.Bytes(), &rows); err != nil || !reflect.DeepEqual(rows, []map[string]any{row}) {
			t.Fatalf("%s did not return exactly the saved row: %s", route, response.Body.String())
		}
	}
	response := call(t, handler, http.MethodGet, history, "", ownerToken, nil)
	status(t, response, http.StatusOK)
	var replay struct {
		Kind     string `json:"kind"`
		Sequence int64  `json:"snapshot_sequence"`
		Snapshot struct {
			Turns []json.RawMessage `json:"turns"`
			Items []json.RawMessage `json:"turn_items"`
		} `json:"snapshot"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &replay); err != nil || replay.Kind != "snapshot" || replay.Sequence != 12 ||
		len(replay.Snapshot.Turns) != 1 || string(replay.Snapshot.Turns[0]) != savedTurn ||
		len(replay.Snapshot.Items) != 1 || string(replay.Snapshot.Items[0]) != savedItem {
		t.Fatalf("rewrite history changed the original projection: %s", response.Body.String())
	}

	response = call(t, handler, http.MethodGet, global, "", outsiderToken, nil)
	status(t, response, http.StatusOK)
	if response.Body.String() != "[]" {
		t.Fatal("global list exposed the unrelated saved row")
	}
	for _, route := range []string{scoped, detail, history} {
		status(t, call(t, handler, http.MethodGet, route, "", outsiderToken, nil), http.StatusForbidden)
		status(t, call(t, handler, http.MethodGet, route, "", "", nil), http.StatusUnauthorized)
	}
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		for _, route := range []string{detail + "/peers", global + "/" + childID, global + "/" + childID + "/events"} {
			status(t, call(t, handler, method, route, "", ownerToken, nil), http.StatusNotFound)
		}
	}
	status(t, call(t, handler, http.MethodPost, scoped, `{}`, ownerToken, nil), http.StatusMethodNotAllowed)
	status(t, call(t, handler, http.MethodPatch, detail, `{"title":"must not change"}`, ownerToken, nil), http.StatusMethodNotAllowed)
	status(t, call(t, handler, http.MethodDelete, detail, "", ownerToken, nil), http.StatusMethodNotAllowed)
	for _, action := range []string{"/reopen", "/prompt"} {
		status(t, call(t, handler, http.MethodPost, detail+action, `{}`, ownerToken, nil), http.StatusNotFound)
	}
	var storedTitle string
	var closed bool
	if err := f.store.Reader.QueryRow(`SELECT title,closed FROM agent_runtime_sessions WHERE id=?`, id).Scan(&storedTitle, &closed); err != nil || storedTitle != title || !closed {
		t.Fatalf("read-only routes changed the stored thread: %v", err)
	}
}
