package daemon

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"testing"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
)

func TestSavedClosedThreadsReadPersonalDraft(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "otto.db")
	ledger := seedMCPReleaseProfile(t, path, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES
		 ('owner','owner','disabled','Owner',0,'2025-12-01T00:00:00Z'),
		 ('admin','admin','disabled','Admin',0,'2025-12-01T00:00:00Z'),
		 ('outsider','outsider','disabled','Outsider',0,'2025-12-01T00:00:00Z');
		INSERT INTO workspaces(id,name,root_path,created_at)
		 VALUES('shared','Shared','/fixture/shared','2025-12-01T00:00:00Z');
		INSERT INTO workspace_members(workspace_id,user_id,role) VALUES('shared','owner','viewer'),('shared','admin','admin');
		INSERT INTO user_feature_grants(user_id,feature,capability)
		 VALUES('owner','agents','view'),('admin','agents','view'),('outsider','agents','view');
		INSERT INTO agent_runtime_sessions(id,workspace_id,provider,title,cwd,closed,created_by,created_at,last_active_at,native_thread_id)
		 VALUES('saved','shared','codex','Saved','/fixture/shared',1,'owner','2025-12-01T00:00:00Z','2025-12-01T00:00:00Z','native-key'),
		       ('open','shared','codex','Open','/fixture/shared',0,'owner','2025-12-01T00:00:00Z','2025-12-01T00:00:00Z','other-native');
		INSERT INTO agent_runtime_entities(session_id,kind,entity_id,sequence,payload_json)
		 VALUES('open','go_continuation','control',0,'{"phase":"ready","generation":"fixture-open"}');
		INSERT INTO runtime_composer_drafts(user_id,workspace_id,session_id,revision,payload_json,updated_at)
		 VALUES('owner','shared','saved',7,'{"text":"fixture private draft","model_default":true,"effort":"high"}',unixepoch()),
		       ('admin','shared','saved',4,'{"text":"expired administrator copy"}',0);`)
		return err
	})
	store, err := state.OpenExistingProfile(ctx, path, state.ExistingRelease0710)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	tokens := auth.New(store)
	router := newRouter()
	cache := access.NewGrantCache()
	grants := access.NewGrantsRepo(store).WithCache(cache)
	mountSavedClosedThreads(router, store, tokens, grants)
	bearer := func(id string) string {
		t.Helper()
		token, err := tokens.Issue(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}

	const route = "/api/v1/runtime-sessions/saved/draft"
	owner := bearer("owner")
	reply := call(t, router, http.MethodGet, route, "", owner, nil)
	status(t, reply, http.StatusOK)
	want := map[string]any{"revision": float64(7), "draft": map[string]any{
		"text": "fixture private draft", "images": []any{}, "model": nil, "model_default": true,
		"effort": "high", "access_mode": nil, "fresh_context": false, "context": []any{},
	}}
	if body := jsonBody(t, reply); !reflect.DeepEqual(body, want) {
		t.Fatalf("closed draft changed: %#v", body)
	}
	adminToken := bearer("admin")
	admin := call(t, router, http.MethodGet, route, "", adminToken, nil)
	status(t, admin, http.StatusOK)
	if got := jsonBody(t, admin); got["revision"] != float64(5) || got["draft"] != nil {
		t.Fatalf("admin scope or expiry was not preserved: %#v", got)
	}
	status(t, call(t, router, http.MethodGet, route, "", bearer("outsider"), nil), http.StatusForbidden)
	status(t, call(t, router, http.MethodGet, "/api/v1/runtime-sessions/native-key/draft", "", owner, nil), http.StatusNotFound)
	status(t, call(t, router, http.MethodGet, route, "", "", nil), http.StatusUnauthorized)
	const open = "/api/v1/runtime-sessions/open"
	status(t, call(t, router, http.MethodGet, open, "", owner, nil), http.StatusOK)
	status(t, call(t, router, http.MethodGet, open+"/draft", "", owner, nil), http.StatusNotFound)

	var revision int
	if err := store.Reader.QueryRowContext(ctx, "SELECT revision FROM runtime_composer_drafts WHERE user_id='admin'").
		Scan(&revision); err != nil || revision != 4 || mcpReleaseLedgerWitness(t, store.Reader) != ledger {
		t.Fatalf("closed draft GET wrote state: revision=%d error=%v", revision, err)
	}

	if _, err := store.Writer.ExecContext(ctx, "UPDATE user_feature_grants SET capability='edit'"); err != nil {
		t.Fatal(err)
	}
	cache.Clear()
	agent, err := sessionsrepo.New(store).Create(ctx, sessionsrepo.NewSession{
		WorkspaceID: "shared", CreatedBy: "admin", Kind: sessionmodel.Agent, Provider: "codex", CWD: "/fixture/shared",
	})
	if err != nil {
		t.Fatal(err)
	}
	managed, _, err := tokens.IssueSessionAPIToken(ctx, "admin", agent.ID)
	if err != nil {
		t.Fatal(err)
	}
	status(t, call(t, router, http.MethodGet, route, "", managed, nil), http.StatusForbidden)
	status(t, call(t, router, http.MethodPut, route, `{"revision":5,"draft":{}}`, managed, nil), http.StatusForbidden)
	status(t, call(t, router, http.MethodPut, open+"/draft", `{"revision":0,"draft":{}}`, adminToken, nil), http.StatusNotFound)
	const valid = `{"revision":5,"draft":{"text":"admin fixture edit","images":[{"mime":"application/pdf","name":"local.pdf","data_base64":"JVBERi0=","path":"/fixture/ignore-this"}],"model_default":true}}`
	status(t, call(t, router, http.MethodPut, route, valid, owner, nil), http.StatusForbidden)
	status(t, call(t, router, http.MethodPut, route, valid, bearer("outsider"), nil), http.StatusForbidden)
	const mislabeled = `{"revision":5,"draft":{"images":[{"mime":"image/png","name":"wrong.png","data_base64":"JVBERi0="}]}}`
	status(t, call(t, router, http.MethodPut, route, mislabeled, adminToken, nil), http.StatusBadRequest)
	status(t, call(t, router, http.MethodPut, route, `{"revision":4,"draft":{"text":"stale"}}`, adminToken, nil), http.StatusConflict)
	saved := call(t, router, http.MethodPut, route, valid, adminToken, nil)
	status(t, saved, http.StatusOK)
	result := jsonBody(t, saved)
	if result["revision"] != float64(6) {
		t.Fatalf("expired revision was not advanced: %#v", result)
	}
	if image := result["draft"].(map[string]any)["images"].([]any)[0].(map[string]any); image["path"] != nil {
		t.Fatal("client-supplied path escaped into stored draft")
	}

	deferWriter := make(chan struct{})
	replies := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		go func() {
			<-deferWriter
			replies <- call(t, router, http.MethodPut, route, `{"revision":6,"draft":{}}`, adminToken, nil)
		}()
	}
	close(deferWriter)
	counts := map[int]int{}
	for range 2 {
		counts[(<-replies).Code]++
	}
	if counts[http.StatusOK] != 1 || counts[http.StatusConflict] != 1 {
		t.Fatalf("two equal revisions did not produce a single successful save: %v", counts)
	}
	admin = call(t, router, http.MethodGet, route, "", adminToken, nil)
	status(t, admin, http.StatusOK)
	if got := jsonBody(t, admin); got["revision"] != float64(7) || got["draft"] != nil {
		t.Fatalf("clearing the draft did not retain its revision: %#v", got)
	}
	reply = call(t, router, http.MethodGet, route, "", owner, nil)
	status(t, reply, http.StatusOK)
	if !reflect.DeepEqual(jsonBody(t, reply), want) {
		t.Fatal("admin save changed the owner draft")
	}

	if _, err := store.Writer.ExecContext(ctx, "UPDATE user_feature_grants SET capability='view' WHERE user_id='admin'"); err != nil {
		t.Fatal(err)
	}
	credential, err := tokens.Authenticate(ctx, adminToken)
	if err != nil {
		t.Fatal(err)
	}
	if err := grants.CheckGlobal(ctx, credential.EffectiveUser, access.Agents, access.Edit, "fixture cached edit"); err != nil {
		t.Fatalf("expected old Edit in the outer route cache: %v", err)
	}
	status(t, call(t, router, http.MethodPut, route, `{"revision":7,"draft":{"text":"revoked"}}`, adminToken, nil), http.StatusForbidden)
	admin = call(t, router, http.MethodGet, route, "", adminToken, nil)
	status(t, admin, http.StatusOK)
	if got := jsonBody(t, admin); got["revision"] != float64(7) || got["draft"] != nil ||
		mcpReleaseLedgerWitness(t, store.Reader) != ledger {
		t.Fatalf("denied draft write changed its tombstone or release ledger: %#v", got)
	}
}

func TestSavedClosedThreadsDraftUnavailableOnFreshStore(t *testing.T) {
	ctx := t.Context()
	store, err := featureFixtureStore(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	structured, err := store.HasStructuredThreadStorage(ctx)
	if err != nil || !structured || store.IsExistingRelease() {
		t.Fatalf("expected fresh structured fixture, got structured=%v legacy=%v error=%v", structured, store.IsExistingRelease(), err)
	}
	router := newRouter()
	mountSavedClosedThreads(router, store, auth.New(store), access.NewGrantsRepo(store))
	const path = "/api/v1/runtime-sessions/saved/draft"
	status(t, call(t, router, http.MethodGet, path, "", "", nil), http.StatusNotFound)
	status(t, call(t, router, http.MethodPut, path, `{"revision":0,"draft":{}}`, "", nil), http.StatusNotFound)
}
