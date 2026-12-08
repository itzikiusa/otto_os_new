package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"path/filepath"
	"slices"
	"testing"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/state"
)

func TestMountedAdoptedThreadListsKeepWorkspaceAndOwnerScope(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "otto.db")
	const stamp = "2025-12-01T00:00:00Z"
	ledger := seedMCPReleaseProfile(t, path, func(tx *sql.Tx) error {
		queries := []string{
			`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES
			 ('owner','owner','disabled','Owner',0,'` + stamp + `'),
			 ('admin','admin','disabled','Admin',0,'` + stamp + `'),
			 ('foreign-user','foreign-user','disabled','Foreign',0,'` + stamp + `'),
			 ('ungranted','ungranted','disabled','Ungranted',0,'` + stamp + `')`,
			`INSERT INTO workspaces(id,name,root_path,created_at) VALUES
			 ('shared','Shared','/fixture/shared','` + stamp + `'),
			 ('foreign','Foreign','/fixture/foreign','` + stamp + `')`,
			`INSERT INTO workspace_members(workspace_id,user_id,role) VALUES
			 ('shared','owner','viewer'),('shared','admin','admin'),('shared','ungranted','admin'),
			 ('foreign','foreign-user','editor')`,
			`INSERT INTO user_feature_grants(user_id,feature,capability) VALUES
			 ('owner','agents','view'),('admin','agents','view'),('foreign-user','agents','view')`,
			`INSERT INTO agent_runtime_sessions (id,workspace_id,provider,title,cwd,closed,created_by,created_at,last_active_at,meta) VALUES
			 ('owner-ordinary','shared','codex','Owner ordinary','/fixture/shared',1,'owner','` + stamp + `','2025-12-01T01:00:00Z','{"source":"ide","origin":{"id":"target"}}'),
			 ('admin-ordinary','shared','claude','Admin ordinary','/fixture/shared',1,'admin','` + stamp + `','2025-12-01T02:00:00Z',NULL),
			 ('owner-other-origin','shared','codex','Owner other origin','/fixture/shared',1,'owner','` + stamp + `','2025-12-01T03:00:00Z','{"source":"workflow","origin":{"id":"other"}}'),
			 ('owner-flow','shared','codex','Owner saved Workflow','/fixture/shared',1,'owner','` + stamp + `','2025-12-01T04:00:00Z','{"source":"workflow","origin":{"id":"target"}}'),
			 ('admin-flow','shared','claude','Admin saved Workflow','/fixture/shared',1,'admin','` + stamp + `','2025-12-01T05:00:00Z','{"source":"workflow","origin":{"id":"target"}}'),
			 ('owner-no-membership','foreign','codex','Owner missing membership','/fixture/foreign',1,'owner','` + stamp + `','2025-12-01T06:00:00Z',NULL),
			 ('foreign-ordinary','foreign','codex','Foreign ordinary','/fixture/foreign',1,'foreign-user','` + stamp + `','2025-12-01T07:00:00Z',NULL)`,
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
	issue := func(user string) string {
		t.Helper()
		token, err := tokens.Issue(ctx, user)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	assertIDs := func(token, route string, want ...string) {
		t.Helper()
		response := call(t, router, http.MethodGet, route, "", token, nil)
		status(t, response, http.StatusOK)
		var rows []struct {
			ID          string `json:"id"`
			Status      string `json:"status"`
			WorkspaceID string `json:"workspace_id"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &rows); err != nil {
			t.Fatal(err)
		}
		if rows == nil {
			t.Fatalf("%s returned null, want a JSON array", route)
		}
		ids := make([]string, 0, len(rows))
		for _, row := range rows {
			if row.Status != "closed" || row.WorkspaceID != "shared" {
				t.Fatalf("%s returned an unexpected runtime row: %+v", route, row)
			}
			ids = append(ids, row.ID)
		}
		if !slices.Equal(ids, want) {
			t.Fatalf("%s IDs = %v, want %v", route, ids, want)
		}
	}
	const global = "/api/v1/runtime-sessions"
	const shared = "/api/v1/workspaces/shared/runtime-sessions"
	const foreign = "/api/v1/workspaces/foreign/runtime-sessions"
	owner := issue("owner")
	admin := issue("admin")
	assertIDs(owner, global, "owner-ordinary")
	assertIDs(admin, global+"?workspace_id=shared&source=workflow&origin_id=target", "admin-ordinary")
	assertIDs(owner, shared+"?workspace_id=foreign&created_by=admin", "owner-ordinary")
	assertIDs(admin, shared, "admin-ordinary", "owner-ordinary")
	assertIDs(owner, shared+"?source=&origin_id=", "owner-ordinary")
	assertIDs(owner, shared+"?source=workflow", "owner-flow", "owner-other-origin")
	assertIDs(owner, shared+"?origin_id=target", "owner-flow", "owner-ordinary")
	assertIDs(admin, shared+"?source=workflow&origin_id=target", "admin-flow", "owner-flow")
	assertIDs(owner, shared+"?source=workflow&origin_id=target", "owner-flow")
	assertIDs(owner, shared+"?source=workflow&origin_id=missing")

	status(t, call(t, router, http.MethodGet, shared, "", "", nil), http.StatusUnauthorized)
	status(t, call(t, router, http.MethodGet, shared, "", issue("ungranted"), nil), http.StatusForbidden)
	status(t, call(t, router, http.MethodGet, shared, "", issue("foreign-user"), nil), http.StatusForbidden)
	status(t, call(t, router, http.MethodGet, foreign+"?source=workflow&origin_id=target", "", owner, nil), http.StatusForbidden)
	if got := mcpReleaseLedgerWitness(t, store.Reader); got != ledger {
		t.Fatal("list reads changed preceding release ledger")
	}
}
