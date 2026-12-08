package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/state"
)

func TestSavedClosedThreadsReleaseList(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "otto.db")
	const stamp = "2025-12-01T00:00:00Z"
	const historicalReply = "  Earlier reply & <literal>\n\n```go\n\tif a < b && ready {\n\t\tprintln(\"a & b\")\n\t}\n```\n"
	ledger := seedMCPReleaseProfile(t, path, func(tx *sql.Tx) error {
		statements := []string{
			`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES
			 ('owner','owner','disabled','Owner',0,?),('peer','peer','disabled','Peer',0,?),
			 ('ungranted','ungranted','disabled','Ungranted',0,?),('root','root','disabled','Root',1,?)`,
			`INSERT INTO workspaces(id,name,root_path,created_at) VALUES
			 ('shared','Shared','/fixture/shared',?),('foreign','Foreign','/fixture/foreign',?),
			 ('scratch','Scratch','/fixture/scratch',?)`,
			`INSERT INTO workspace_members(workspace_id,user_id,role) VALUES
			 ('shared','owner','viewer'),('shared','peer','admin'),('shared','ungranted','admin')`,
			`INSERT INTO user_feature_grants(user_id,feature,capability) VALUES
			 ('owner','agents','view'),('peer','agents','view')`,
			`INSERT INTO agent_runtime_sessions
			 (id,workspace_id,provider,title,cwd,closed,created_by,created_at,last_active_at,meta)
			 VALUES
			 ('parent','shared','claude','Saved parent','/fixture/shared',1,'owner','2025-12-01T00:00:00Z','2025-12-01T01:00:00Z',NULL),
			 ('child','shared','codex','Saved child','/fixture/shared',1,'owner','2025-12-01T00:00:00Z','2025-12-01T02:00:00.123Z','{"personal_agent":"synthetic"}'),
			 ('other-owner','shared','codex','Peer closed','/fixture/shared',1,'peer','2025-12-01T00:00:00Z','2025-12-01T03:00:00Z',NULL),
			 ('lost-membership','foreign','codex','Foreign closed','/fixture/foreign',1,'owner','2025-12-01T00:00:00Z','2025-12-01T04:00:00Z',NULL),
			 ('unjoined-scratch','scratch','codex','Scratch closed','/fixture/scratch',1,'owner','2025-12-01T00:00:00Z','2025-12-01T05:00:00Z',NULL),
			 ('dormant','shared','codex','Dormant','/fixture/shared',0,'owner','2025-12-01T00:00:00Z','2025-12-01T06:00:00Z',NULL),
			 ('workflow','shared','codex','Workflow','/fixture/shared',1,'owner','2025-12-01T00:00:00Z','2025-12-01T07:00:00Z','{"source":"workflow"}'),
			 ('future','shared','unknown','Future','/fixture/shared',1,'owner','2025-12-01T00:00:00Z','2025-12-01T08:00:00Z',NULL)`,
			`UPDATE agent_runtime_sessions SET model='fixture-model',effort='high',native_thread_id='native-child',
			 parent_id='parent',last_seq=42,seq_reserved=500,title_auto=1,last_turn_status='failed',last_error_class='provider' WHERE id='child'`,
			`UPDATE agent_runtime_sessions SET last_seq=-1,last_turn_status='completed',last_error_class='stale' WHERE id='parent'`,
			`INSERT INTO agent_runtime_entities(session_id,kind,entity_id,sequence,payload_json)
			 VALUES
			 ('child','provider_thread','thread',9,'{"native_thread_id":"native-child","updated_at":"2025-12-01T00:00:00Z"}'),
			 ('child','turn','turn-1',10,'{"id":"turn-1","ordinal":1,"status":"completed","started_at":null,"completed_at":null}'),
			 ('child','turn','turn-2',20,'{"id":"turn-2","ordinal":2,"status":"completed","started_at":null,"completed_at":null}'),
			 ('child','turn','saved-turn',42,'{"id":"saved-turn","ordinal":3,"status":"failed","started_at":null,"completed_at":null}'),
			 ('child','turn_item','user-1',11,'{"id":"user-1","ordinal":1,"turn_id":"turn-1","status":"completed","type":"user_message","text":"earlier prompt","title":null,"started_at":null,"completed_at":null,"updated_at":"2025-12-01T00:00:00Z"}'),
			 ('child','turn_item','assistant-2',21,
			  json_set('{"id":"assistant-2","ordinal":2,"turn_id":"turn-2","status":"completed","type":"assistant_message","message_id":"msg-2","streaming":false,"title":null,"started_at":null,"completed_at":null,"updated_at":"2025-12-01T00:00:00Z"}','$.text',?)),
			 ('child','turn_item','command-3',41,'{"id":"command-3","ordinal":3,"turn_id":"saved-turn","status":"completed","type":"command_execution","input":"echo fixture","output":"full fixture output","title":null,"started_at":null,"completed_at":null,"updated_at":"2025-12-01T00:00:00Z"}'),
			 ('child','queue','queue',43,'[{"id":"pending","created_at":"2025-12-01T00:00:00Z","req":{"text":"pending text","images":[{"mime":"image/png","data_base64":"AA=="}],"files":[{"mime":"application/pdf","name":"fixture.pdf","data_base64":"AA==","path":"private queued field"}]},"error":"earlier failure"}]'),
			 ('other-owner','turn_item','foreign-item',28,'{"id":"foreign-item","ordinal":1,"turn_id":null,"status":"completed","type":"user_message","text":"foreign fixture","updated_at":"2025-12-01T00:00:00Z"}')`,
			`UPDATE workspaces SET archived=1 WHERE id='shared'`,
		}
		for i, query := range statements {
			var args []any
			switch i {
			case 0:
				args = []any{stamp, stamp, stamp, stamp}
			case 1:
				args = []any{stamp, stamp, stamp}
			case 7:
				args = []any{historicalReply}
			}
			if _, err := tx.ExecContext(ctx, query, args...); err != nil {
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
	const route = "/api/v1/runtime-sessions"
	status(t, call(t, router, http.MethodGet, route, "", "", nil), http.StatusUnauthorized)
	status(t, call(t, router, http.MethodGet, route, "", tokenFor("ungranted"), nil), http.StatusForbidden)
	mcpToken, err := tokens.IssueMCPToken(ctx, "root", nil)
	if err != nil {
		t.Fatal(err)
	}
	status(t, call(t, router, http.MethodGet, route, "", mcpToken, nil), http.StatusForbidden)

	list := func(token, path string, wantIDs ...string) []map[string]any {
		t.Helper()
		response := call(t, router, http.MethodGet, path, "", token, nil)
		status(t, response, http.StatusOK)
		var rows []map[string]any
		if err := json.Unmarshal(response.Body.Bytes(), &rows); err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, row := range rows {
			id, _ := row["id"].(string)
			ids = append(ids, id)
			if row["status"] != "closed" {
				t.Fatalf("thread %q status = %v", id, row["status"])
			}
		}
		if !reflect.DeepEqual(ids, wantIDs) {
			t.Fatalf("got thread ids %v, want %v", ids, wantIDs)
		}
		return rows
	}
	owner := tokenFor("owner")
	rows := list(owner, route+"?workspace_id=foreign&created_by=peer", "child", "parent")
	peer := tokenFor("peer")
	list(peer, route, "other-owner")
	root := tokenFor("root")
	list(root, route, "unjoined-scratch", "lost-membership", "other-owner", "child", "parent")

	wantChild := map[string]any{
		"id": "child", "workspace_id": "shared", "provider": "codex", "title": "Saved child",
		"cwd": "/fixture/shared", "model": "fixture-model", "effort": "high", "native_thread_id": "native-child",
		"status": "closed", "access_mode": "approval-required", "created_by": "owner",
		"created_at": stamp, "last_active_at": "2025-12-01T02:00:00.123Z", "last_sequence": float64(42),
		"parent_id": "parent", "meta": map[string]any{"personal_agent": "synthetic"},
		"capabilities": map[string]any{
			"steer": true, "images": true, "files": true, "plan": true,
			"efforts": []any{"minimal", "low", "medium", "high", "xhigh"},
		},
		"lifecycle_actions": map[string]any{"delete": false, "close": false, "reopen": false, "queue_delivery": false},
		"title_auto":        true, "last_turn_status": "failed", "last_error_class": "provider",
	}
	if !reflect.DeepEqual(rows[0], wantChild) {
		t.Fatalf("saved child = %#v", rows[0])
	}
	if _, exists := rows[1]["meta"]; exists || rows[1]["last_error_class"] != nil ||
		rows[1]["last_sequence"] != float64(0) || rows[1]["last_turn_status"] != "completed" {
		t.Fatalf("previous format parent = %#v", rows[1])
	}
	status(t, call(t, router, http.MethodDelete, route+"/child", "", owner, nil), http.StatusMethodNotAllowed)
	status(t, call(t, router, http.MethodHead, route, "", owner, nil), http.StatusForbidden)
	head := call(t, router, http.MethodHead, route, "", root, nil)
	status(t, head, http.StatusOK)
	if head.Body.Len() != 0 || head.Header().Get("Content-Length") == "" {
		t.Fatalf("HEAD body length %d, headers %v", head.Body.Len(), head.Header())
	}
	t.Run("known detail and cursor history", func(t *testing.T) {
		checkSavedClosedThreadHistory(t, router, route, owner, peer, root, mcpToken, wantChild, historicalReply)
	})
	var entity string
	if err := store.Reader.QueryRowContext(ctx, `SELECT payload_json FROM agent_runtime_entities
		WHERE session_id='child' AND kind='turn' AND entity_id='saved-turn' AND sequence=42`).Scan(&entity); err != nil || entity != `{"id":"saved-turn","ordinal":3,"status":"failed","started_at":null,"completed_at":null}` {
		t.Fatalf("saved history entity = %q, error %v", entity, err)
	}
	if _, err := store.Writer.ExecContext(ctx, "UPDATE user_feature_grants SET capability='edit' WHERE user_id='peer' AND feature='agents'"); err != nil {
		t.Fatal(err)
	}
	t.Run("closed title and saved preferences", func(t *testing.T) {
		checkSavedThreadEdit(t, router, owner, peer, root, mcpToken)
	})
	if got := mcpReleaseLedgerWitness(t, store.Reader); got != ledger {
		t.Fatal("reader changed preceding release ledger")
	}
}

func checkSavedClosedThreadHistory(t *testing.T, router http.Handler, route, owner, peer, root, mcp string, wantDetail map[string]any, historicalReply string) {
	t.Helper()
	get := func(path, token string, code int) map[string]any {
		t.Helper()
		w := call(t, router, http.MethodGet, route+path, "", token, nil)
		status(t, w, code)
		var body map[string]any
		if strings.Contains(w.Body.String(), "foreign fixture") || strings.Contains(w.Body.String(), "private queued field") {
			t.Fatal("history exposed foreign content or internal queue payload")
		}
		if code == http.StatusOK {
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
		}
		return body
	}
	for _, token := range []string{owner, peer, root} {
		if got := get("/child", token, http.StatusOK); !reflect.DeepEqual(got, wantDetail) {
			t.Fatalf("detail = %#v", got)
		}
	}
	for _, suffix := range []string{"", "/events"} {
		get("/other-owner"+suffix, owner, http.StatusForbidden)
		get("/lost-membership"+suffix, owner, http.StatusForbidden)
		get("/native-child"+suffix, root, http.StatusNotFound)
		get("/dormant"+suffix, root, http.StatusNotFound)
		get("/child"+suffix, mcp, http.StatusForbidden)
	}
	get("/workflow", owner, http.StatusOK)
	get("/child/events?before_turn_ordinal=4294967296", owner, http.StatusBadRequest)
	get("/child/events?tail_turns=1&tail_turns=2", owner, http.StatusBadRequest)

	page := func(query string, ordinal, older float64, turn, itemID string) (map[string]any, map[string]any) {
		t.Helper()
		reply := get("/child/events?"+query, owner, http.StatusOK)
		snapshot, _ := reply["snapshot"].(map[string]any)
		if reply["kind"] != "snapshot" || reply["snapshot_sequence"] != float64(500) ||
			snapshot["oldest_turn_ordinal"] != ordinal {
			t.Fatalf("cursor page = %#v", reply)
		}
		if older == 0 {
			if _, ok := snapshot["has_older"]; ok {
				t.Fatalf("terminal page emits has_older = %#v", snapshot)
			}
			if _, ok := snapshot["older_turns"]; ok {
				t.Fatalf("terminal page emits older_turns = %#v", snapshot)
			}
		} else if snapshot["has_older"] != true || snapshot["older_turns"] != older {
			t.Fatalf("earlier cursor count = %#v", snapshot)
		}
		turns, _ := snapshot["turns"].([]any)
		items, _ := snapshot["turn_items"].([]any)
		if len(turns) != 1 || len(items) != 1 || turns[0].(map[string]any)["id"] != turn ||
			items[0].(map[string]any)["id"] != itemID {
			t.Fatalf("page order or range = %#v", snapshot)
		}
		return snapshot, items[0].(map[string]any)
	}
	tail, compact := page("after_sequence=0&tail_turns=1&max_lines=1024&compact=true", 3, 2, "saved-turn", "command-3")
	if compact["type"] != "command_execution" || compact["detail_omitted"] != true || compact["output"] != nil || compact["input"] != "echo fixture" ||
		!reflect.DeepEqual(tail["provider_thread"], map[string]any{
			"native_thread_id": "native-child", "updated_at": "2025-12-01T00:00:00Z",
		}) || !reflect.DeepEqual(tail["queued_prompts"], []any{map[string]any{
		"id": "pending", "text": "pending text", "created_at": "2025-12-01T00:00:00Z",
		"attachments": float64(2), "error": "earlier failure",
	}}) {
		t.Fatalf("tail public display = %#v", tail)
	}
	older, _ := page("after_sequence=500&before_turn_ordinal=3&limit_turns=1&max_lines=1024&compact=1", 2, 1, "turn-2", "assistant-2")
	_, copySource := page("before_turn_ordinal=3&limit_turns=1&max_lines=10000&compact=true", 2, 1, "turn-2", "assistant-2")
	if _, omitted := copySource["detail_omitted"]; omitted || copySource["type"] != "assistant_message" ||
		copySource["streaming"] != false || copySource["text"] != historicalReply {
		t.Fatalf("older cursor changed the reply's clipboard source: %#v", copySource)
	}
	if !reflect.DeepEqual(older["queued_prompts"], []any{}) || older["provider_session"] != nil || older["provider_thread"] != nil {
		t.Fatalf("older page repeated session metadata = %#v", older)
	}
	page("before_turn_ordinal=2&limit_turns=1&max_lines=1024&compact=1", 1, 0, "turn-1", "user-1")
	page("after_sequence=499&tail_turns=1&compact=1", 3, 2, "saved-turn", "command-3")
	reply := get("/child/events?after_sequence=500&tail_turns=1&compact=1", peer, http.StatusOK)
	if !reflect.DeepEqual(reply, map[string]any{"kind": "events", "last_sequence": float64(500), "events": []any{}}) {
		t.Fatalf("at-cursor answer = %#v", reply)
	}
}

func TestFreshBasicThreadsListsUseMountedRoutes(t *testing.T) {
	f := integrated(t, func(_ *state.Store, options *BootOptions) {
		options.Browser = privateBrowserAdapters(t)
	})
	handler := f.app.handler
	_, rootToken := seedAccount(t, f, "fresh-threads-root", true)
	outsider, outsiderToken := seedAccount(t, f, "fresh-threads-outsider", false)
	status(t, call(t, handler, http.MethodPut, "/api/v1/settings",
		`{"first_party_distribution_v1":{"profile_existed":false,"seed_complete":true,"choices":{"threads":true},"default_route":"threads","failed_manifest":null}}`,
		rootToken, nil), http.StatusOK)
	payload, err := json.Marshal(map[string]string{"name": "Fresh Threads", "root_path": t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	created := call(t, handler, http.MethodPost, "/api/v1/workspaces", string(payload), rootToken, nil)
	status(t, created, http.StatusOK)
	workspaceID, ok := jsonBody(t, created)["id"].(string)
	if !ok || workspaceID == "" {
		t.Fatal("workspace creation did not return its saved ID")
	}
	const global = "/api/v1/runtime-sessions"
	workspace := "/api/v1/workspaces/" + workspaceID + "/runtime-sessions"
	for _, route := range []string{global, workspace} {
		got := call(t, handler, http.MethodGet, route, "", rootToken, nil)
		status(t, got, http.StatusOK)
		if got.Body.String() != "[]" {
			t.Fatalf("GET %s returned %q, want []", route, got.Body.String())
		}
		status(t, call(t, handler, http.MethodGet, route, "", "", nil), http.StatusUnauthorized)
		status(t, call(t, handler, http.MethodGet, route, "", outsiderToken, nil), http.StatusForbidden)
	}
	status(t, call(t, handler, http.MethodPut, "/api/v1/users/"+outsider.ID+"/grants",
		`{"grants":[{"feature":"agents","capability":"view"}]}`, rootToken, nil), http.StatusOK)
	status(t, call(t, handler, http.MethodGet, global, "", outsiderToken, nil), http.StatusOK)
	status(t, call(t, handler, http.MethodGet, workspace, "", outsiderToken, nil), http.StatusForbidden)
	for _, suffix := range []string{"/child", "/child/events"} {
		status(t, call(t, handler, http.MethodGet, global+suffix, "", rootToken, nil), http.StatusNotFound)
	}
	var structuredTables int
	if err := f.store.Reader.QueryRow(`SELECT count(*) FROM sqlite_schema
		WHERE type='table' AND name IN ('agent_runtime_sessions','agent_runtime_entities')`).Scan(&structuredTables); err != nil {
		t.Fatal(err)
	}
	if structuredTables != 2 || f.store.IsExistingRelease() {
		t.Fatal("fresh Threads lists must use the rewrite schema with both structured tables")
	}
}
