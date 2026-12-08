package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"path/filepath"
	"reflect"
	"testing"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/state"
)

func TestMountedSavedThreadPeersAndNavigation(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "otto.db")
	const stamp = "2025-12-01T00:00:00Z"
	ledger := seedMCPReleaseProfile(t, path, func(tx *sql.Tx) error {
		queries := []string{
			`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES
			 ('owner','owner','disabled','Owner',0,'` + stamp + `'), ('other','other','disabled','Other',0,'` + stamp + `'),
			 ('admin','admin','disabled','Admin',0,'` + stamp + `'), ('ungranted','ungranted','disabled','Ungranted',0,'` + stamp + `')`,
			`INSERT INTO workspaces(id,name,root_path,created_at) VALUES
			 ('shared','Shared','/fixture/shared','` + stamp + `'), ('outside','Outside','/fixture/outside','` + stamp + `')`,
			`INSERT INTO workspace_members(workspace_id,user_id,role) VALUES
			 ('shared','owner','editor'),('shared','other','editor'),('shared','admin','admin'),('shared','ungranted','admin')`,
			`INSERT INTO user_feature_grants(user_id,feature,capability) VALUES
			 ('owner','agents','view'),('other','agents','view'),('admin','agents','view')`,
			`INSERT INTO agent_runtime_sessions (id,workspace_id,provider,title,cwd,closed,created_by,created_at,last_active_at,parent_id,native_thread_id,meta) VALUES
			 ('parent','shared','claude','Saved parent','/fixture/shared',1,'owner','` + stamp + `','2025-12-01T01:00:00Z',NULL,'native-parent',NULL),
			 ('previous','shared','codex','Closed sibling','/fixture/shared',1,'owner','` + stamp + `','2025-12-01T02:00:00Z','parent',NULL,NULL),
			 ('child','shared','codex','Saved child','/fixture/shared',0,'owner','` + stamp + `','2025-12-01T03:00:00Z','parent','native-child','{"child_of":{"id":"parent","by":"person"}}'),
			 ('sibling','shared','claude','Saved sibling','/fixture/shared',0,'owner','` + stamp + `','2025-12-01T04:00:00Z','parent',NULL,'{"child_of":{"id":"parent","by":"person"}}'),
			 ('different-owner','shared','codex','Broken relation','/fixture/shared',0,'other','` + stamp + `','2025-12-01T05:00:00Z','parent',NULL,NULL),
			 ('different-ws','outside','codex','Broken workspace','/fixture/outside',0,'owner','` + stamp + `','2025-12-01T06:00:00Z','parent',NULL,NULL),
			 ('unlinked','shared','codex','Outside saved slice','/fixture/shared',0,'owner','` + stamp + `','2025-12-01T07:00:00Z',NULL,NULL)`,
			`UPDATE agent_runtime_sessions SET last_seq=1, seq_reserved=1, last_turn_status='completed' WHERE id='child'`,
			`INSERT INTO agent_runtime_entities(session_id,kind,entity_id,sequence,payload_json)
			 VALUES ('child','provider_thread','thread',1,'{"native_thread_id":"native-child","updated_at":"` + stamp + `"}')`,
		}
		for _, query := range queries {
			if _, err := tx.ExecContext(ctx, query); err != nil {
				return err
			}
		}
		return nil
	})
	store, err := state.OpenExistingProfile(ctx, path, state.ExistingRelease0710)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	tokens := auth.New(store)
	router := newRouter()
	mountSavedClosedThreads(router, store, tokens, access.NewGrantsRepo(store))
	tokenFor := func(user string) string {
		t.Helper()
		token, err := tokens.Issue(ctx, user)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	get := func(path, token string, want int, target any) {
		t.Helper()
		r := call(t, router, http.MethodGet, savedClosedThreadsPath+path, "", token, nil)
		status(t, r, want)
		if target != nil {
			if err := json.Unmarshal(r.Body.Bytes(), target); err != nil {
				t.Fatal(err)
			}
		}
	}
	owner := tokenFor("owner")
	var list []map[string]any
	get("", owner, http.StatusOK, &list)
	if len(list) != 2 || list[0]["id"] != "previous" || list[1]["id"] != "parent" {
		t.Fatalf("unmodified global inventory = %#v", list)
	}
	var got []map[string]any
	get("/parent/peers?workspace_id=outside&created_by=other", owner, http.StatusOK, &got)
	want := []map[string]any{
		{"id": "sibling", "provider": "claude", "title": "Saved sibling", "status": "dormant", "is_self": false},
		{"id": "child", "provider": "codex", "title": "Saved child", "status": "dormant", "is_self": false},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("open peer payload = %#v", got)
	}
	var child map[string]any
	get("/child", owner, http.StatusOK, &child)
	if child["id"] != "child" || child["parent_id"] != "parent" || child["native_thread_id"] != "native-child" ||
		child["status"] != "dormant" || child["last_turn_status"] != "completed" ||
		!reflect.DeepEqual(child["meta"], map[string]any{"child_of": map[string]any{"id": "parent", "by": "person"}}) {
		t.Fatalf("child navigation detail = %#v", child)
	}
	var history map[string]any
	get("/child/events?after_sequence=0&tail_turns=1", owner, http.StatusOK, &history)
	snapshot, _ := history["snapshot"].(map[string]any)
	if got := snapshot["provider_thread"]; history["kind"] != "snapshot" || !reflect.DeepEqual(got, map[string]any{"native_thread_id": "native-child", "updated_at": stamp}) {
		t.Fatalf("saved provider thread projection = %#v", history)
	}
	var parent map[string]any
	get("/"+child["parent_id"].(string), owner, http.StatusOK, &parent)
	if parent["id"] != "parent" || parent["native_thread_id"] != "native-parent" || parent["status"] != "closed" {
		t.Fatalf("parent navigation detail = %#v", parent)
	}
	got = nil
	get("/child/peers", tokenFor("admin"), http.StatusOK, &got)
	want[1]["is_self"] = true
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("peers from child = %#v", got)
	}
	get("/parent/peers", "", http.StatusUnauthorized, nil)
	get("/parent/peers", tokenFor("ungranted"), http.StatusForbidden, nil)
	get("/parent/peers", tokenFor("other"), http.StatusForbidden, nil)
	get("/child", tokenFor("other"), http.StatusForbidden, nil)
	get("/missing/peers", owner, http.StatusNotFound, nil)
	get("/unlinked/peers", owner, http.StatusNotFound, nil)
	get("/unlinked", owner, http.StatusNotFound, nil)
	get("/different-ws", owner, http.StatusNotFound, nil)
	get("/different-owner", tokenFor("other"), http.StatusNotFound, nil)
	mcp, err := tokens.IssueMCPToken(ctx, "owner", nil)
	if err != nil {
		t.Fatal(err)
	}
	get("/parent/peers", mcp, http.StatusForbidden, nil)
	status(t, call(t, router, http.MethodPost, savedClosedThreadsPath+"/parent/peers", `{}`, owner, nil), http.StatusMethodNotAllowed)
	if _, err := store.Writer.ExecContext(ctx, `UPDATE user_feature_grants SET capability='edit' WHERE user_id='owner' AND feature='agents'`); err != nil {
		t.Fatal(err)
	}
	status(t, call(t, router, http.MethodPatch, savedClosedThreadsPath+"/child", `{"title":"must stay read-only"}`, owner, nil), http.StatusNotFound)
	head := call(t, router, http.MethodHead, savedClosedThreadsPath+"/parent/peers", "", owner, nil)
	status(t, head, http.StatusOK)
	if head.Body.Len() != 0 || head.Header().Get("Content-Length") == "" {
		t.Fatalf("HEAD body length %d, headers %v", head.Body.Len(), head.Header())
	}
	if _, err := store.Writer.ExecContext(ctx, `UPDATE workspace_members SET role='viewer' WHERE user_id='owner' AND workspace_id='shared'`); err != nil {
		t.Fatal(err)
	}
	get("/child", owner, http.StatusOK, nil)
	get("/parent/peers", owner, http.StatusForbidden, nil)
	if _, err := store.Writer.ExecContext(ctx, `DELETE FROM workspace_members WHERE user_id='owner' AND workspace_id='shared'`); err != nil {
		t.Fatal(err)
	}
	get("/child", owner, http.StatusForbidden, nil)
	get("/parent/peers", owner, http.StatusForbidden, nil)
	if got := mcpReleaseLedgerWitness(t, store.Reader); got != ledger {
		t.Fatal("reader changed preceding release ledger")
	}
}
