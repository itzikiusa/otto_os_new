package daemon

import (
	"context"
	"database/sql"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/state"
)

func TestMountedSavedThreadItemDetail(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "otto.db")
	const stamp = "2025-12-01T00:00:00Z"
	const itemID = "item/shared"
	const picked = `{ "id":"item/shared", "turn_id":"turn-1", "ordinal":1, "status":"completed", "type":"command_execution", "input":"echo fixture", "output":"synthetic <tool> output", "updated_at":"2025-12-01T00:00:00Z" }`
	const sibling = `{"id":"item/shared","turn_id":null,"ordinal":1,"status":"completed","type":"command_execution","input":"echo sibling","output":"sibling fixture output"}`
	const foreign = `{"id":"item/shared","turn_id":null,"ordinal":1,"status":"completed","type":"command_execution","input":"echo foreign","output":"foreign fixture output"}`
	ledger := seedMCPReleaseProfile(t, path, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES
			('owner','owner','disabled','Owner',0,'`+stamp+`'),('member','member','disabled','Member',0,'`+stamp+`');
			INSERT INTO workspaces(id,name,root_path,created_at) VALUES('shared','Shared','/fixture/shared','`+stamp+`');
			INSERT INTO workspace_members(workspace_id,user_id,role) VALUES('shared','owner','editor'),('shared','member','viewer');
			INSERT INTO user_feature_grants(user_id,feature,capability) VALUES('owner','agents','edit'),('member','agents','view');
			INSERT INTO agent_runtime_sessions(id,workspace_id,provider,title,cwd,closed,created_by,created_at,last_active_at,last_seq,parent_id) VALUES
			 ('items','shared','codex','Picked','/fixture/shared',1,'owner','`+stamp+`','`+stamp+`',9,NULL),
			 ('sibling','shared','codex','Sibling','/fixture/shared',0,'owner','`+stamp+`','`+stamp+`',9,'items'),
			 ('isolated','shared','codex','Isolated','/fixture/shared',1,'owner','`+stamp+`','`+stamp+`',9,NULL),
			 ('foreign','shared','codex','Foreign','/fixture/shared',1,'member','`+stamp+`','`+stamp+`',9,NULL),
			 ('active','shared','codex','Active','/fixture/shared',0,'owner','`+stamp+`','`+stamp+`',9,NULL);
			INSERT INTO agent_runtime_entities(session_id,kind,entity_id,sequence,payload_json) VALUES
			 ('items','turn','turn-1',1,'{"id":"turn-1","ordinal":1,"status":"completed","started_at":null,"completed_at":null}'),
			 ('isolated','turn_item','wrong-id',3,'{"id":"another-id","type":"command_execution","output":"wrong-id fixture output"}'),
			 ('isolated','turn_item','unsupported',4,'{"id":"unsupported","type":"future_item","text":"unsupported fixture output"}'),
			 ('active','go_continuation','control',0,'{"generation":"fixture-generation","phase":"ready"}');`); err != nil {
			return err
		}
		for _, row := range []struct{ id, payload string }{
			{"items", picked}, {"sibling", sibling}, {"foreign", foreign}, {"active", picked},
		} {
			if _, err := tx.ExecContext(ctx, `INSERT INTO agent_runtime_entities(session_id,kind,entity_id,sequence,payload_json)
				VALUES (?,'turn_item',?,2,?)`, row.id, itemID, row.payload); err != nil {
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
	bearer := func(id string) string {
		t.Helper()
		token, err := tokens.Issue(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	owner, member := bearer("owner"), bearer("member")
	const route = "/api/v1/runtime-sessions/"
	const itemRoute = "/items/item%2Fshared"
	tail := call(t, router, http.MethodGet, route+"items/events?after_sequence=0&tail_turns=1&compact=true", "", owner, nil)
	status(t, tail, http.StatusOK)
	if strings.Contains(tail.Body.String(), "synthetic <tool> output") ||
		strings.Contains(tail.Body.String(), `"output":`) || !strings.Contains(tail.Body.String(), `"detail_omitted":true`) {
		t.Fatalf("compact item = %s", tail.Body.String())
	}
	for _, row := range []struct{ session, payload string }{{"items", picked}, {"sibling", sibling}} {
		full := call(t, router, http.MethodGet, route+row.session+itemRoute, "", owner, nil)
		status(t, full, http.StatusOK)
		if full.Body.String() != row.payload || full.Header().Get("Content-Type") != "application/json" {
			t.Fatalf("%s returned the wrong saved bytes: %s", row.session, full.Body.String())
		}
	}
	head := call(t, router, http.MethodHead, route+"items"+itemRoute, "", owner, nil)
	status(t, head, http.StatusOK)
	if head.Body.Len() != 0 || head.Header().Get("Content-Length") != strconv.Itoa(len(picked)) ||
		head.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("HEAD body length %d, headers %v", head.Body.Len(), head.Header())
	}
	for _, tc := range []struct {
		path, token, protected string
		want                   int
	}{
		{"isolated" + itemRoute, owner, "synthetic", http.StatusNotFound},
		{"items/items/turn-1", owner, `"ordinal"`, http.StatusNotFound},
		{"active" + itemRoute, owner, "synthetic", http.StatusNotFound},
		{"foreign" + itemRoute, owner, "foreign fixture output", http.StatusForbidden},
		{"items" + itemRoute, member, "synthetic", http.StatusForbidden},
		{"isolated/items/wrong-id", owner, "wrong-id fixture output", http.StatusInternalServerError},
		{"isolated/items/unsupported", owner, "unsupported fixture output", http.StatusInternalServerError},
	} {
		response := call(t, router, http.MethodGet, route+tc.path, "", tc.token, nil)
		status(t, response, tc.want)
		if strings.Contains(response.Body.String(), tc.protected) {
			t.Fatalf("%s disclosed a protected item: %s", tc.path, response.Body.String())
		}
	}
	if got := mcpReleaseLedgerWitness(t, store.Reader); got != ledger {
		t.Fatal("item reads changed the preceding release ledger")
	}
}

func TestMountedSavedThreadItemRequiresAdmittedStorage(t *testing.T) {
	ctx := context.Background()
	store, err := state.Open(ctx, filepath.Join(t.TempDir(), "legacy-fixture.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	// Model the legacy rewrite receipt while leaving the detached tables
	// present. A mount that guessed from table presence would return 401.
	result, err := store.Writer.ExecContext(ctx, "DELETE FROM _sqlx_migrations WHERE version=262")
	if err != nil {
		t.Fatal(err)
	}
	if count, err := result.RowsAffected(); err != nil || count != 1 {
		t.Fatalf("expected one 0262 receipt in the synthetic fixture: %d, %v", count, err)
	}
	router := newRouter()
	mountSavedClosedThreads(router, store, auth.New(store), access.NewGrantsRepo(store))
	const route = "/api/v1/runtime-sessions/fixture/items/item"
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		status(t, call(t, router, method, route, "", "", nil), http.StatusNotFound)
	}
}
