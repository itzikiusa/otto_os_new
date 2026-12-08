package apiclienthttp

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"testing"
)

type fixtureSecrets struct{ values map[string]string }

func (s *fixtureSecrets) Get(k string) (string, bool, error) { v, ok := s.values[k]; return v, ok, nil }
func (s *fixtureSecrets) Put(k, v string) error              { s.values[k] = v; return nil }
func (s *fixtureSecrets) Delete(k string) error              { delete(s.values, k); return nil }

type fixturePolicy struct{ roles *access.RoleChecker }

func (p fixturePolicy) Authorize(r *http.Request, a auth.Context, pattern string) error {
	if a.ManagedSessionID != nil && r.Method != "GET" && r.Method != "HEAD" {
		return core.Error{Kind: core.Forbidden, Detail: "read-only fixture agent"}
	}
	return nil
}
func (p fixturePolicy) Workspace(c context.Context, a auth.Context, wid string, role auth.Role) error {
	return p.roles.Check(c, a.EffectiveUser, wid, role)
}
func setupHTTP(t *testing.T) http.Handler {
	t.Helper()
	ctx := context.Background()
	s, e := state.Open(ctx, filepath.Join(t.TempDir(), "fixture.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	e = s.WithWrite(ctx, func(tx *sql.Tx) error {
		if _, e := tx.Exec(`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES('viewer','viewer','x','V',0,'2026-01-01T00:00:00Z')`); e != nil {
			return e
		}
		for _, wid := range []string{"w1", "w2"} {
			if _, e := tx.Exec(`INSERT INTO workspaces(id,name,root_path,created_at,settings_json) VALUES(?,?,?,'2026-01-01T00:00:00Z','{"api_client":{"allow_local":true}}')`, wid, wid, "/synthetic"); e != nil {
				return e
			}
		}
		_, e := tx.Exec(`INSERT INTO workspace_members(workspace_id,user_id,role) VALUES('w1','viewer','viewer')`)
		return e
	})
	if e != nil {
		t.Fatal(e)
	}
	bus, e := events.NewBus(events.DefaultCapacity)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(bus.Close)
	h, e := New(Options{Events: bus, Store: s, Secrets: &fixtureSecrets{values: map[string]string{}}, Policy: fixturePolicy{roles: access.NewRoleChecker(s)}, Resolve: func(r *http.Request) (auth.Context, error) {
		switch r.Header.Get("Authorization") {
		case "Bearer root":
			return auth.Context{EffectiveUser: identity.User{ID: "root", IsRoot: true}}, nil
		case "Bearer viewer":
			return auth.Context{EffectiveUser: identity.User{ID: "viewer"}}, nil
		case "Bearer scoped":
			return auth.Context{EffectiveUser: identity.User{ID: "root", IsRoot: true}, Scope: &auth.SessionScope{SessionID: "s"}}, nil
		case "Bearer readonly":
			id := "managed"
			return auth.Context{EffectiveUser: identity.User{ID: "root", IsRoot: true}, ManagedSessionID: &id}, nil
		}
		return auth.Context{}, core.Error{Kind: core.Unauthorized}
	}})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = h.(*handler).executor.Close() })
	return h
}
func call(h http.Handler, method, path, token, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}
func bodyObject(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if e := json.Unmarshal(w.Body.Bytes(), &m); e != nil {
		t.Fatal(w.Code, w.Body.String(), e)
	}
	return m
}
func TestHTTPAdmissionBeforeDecodeAndReadRoles(t *testing.T) {
	h := setupHTTP(t)
	base := "/api/v1/workspaces/w1/api-client/requests"
	for _, c := range []struct {
		Token  string
		Status int
	}{{"", 401}, {"viewer", 403}, {"scoped", 403}, {"readonly", 403}} {
		w := call(h, "POST", base, c.Token, "{")
		if w.Code != c.Status {
			t.Fatal(c, w.Code, w.Body.String())
		}
	}
	w := call(h, "GET", base, "viewer", "")
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call(h, "GET", "/api/v1/workspaces/w2/api-client/requests", "viewer", "")
	if w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestHTTPSavedSecretDefaultsProjectionAndCrossWorkspace(t *testing.T) {
	h := setupHTTP(t)
	base := "/api/v1/workspaces/w1/api-client/requests"
	w := call(h, "POST", base, "root", `{"name":" One ","method":"get","url":"https://fixture.test","auth":{"type":"bearer","token":"synthetic-secret"},"extras":{"scripts":{"pre":"private"}}}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	m := bodyObject(t, w)
	if strings.Contains(w.Body.String(), "synthetic-secret") || m["method"] != "GET" || m["name"] != "One" || m["body_mode"] != "none" {
		t.Fatal(m)
	}
	id := m["id"].(string)
	w = call(h, "GET", base+"/summaries", "root", "")
	if w.Code != 200 || strings.Contains(w.Body.String(), "private") || strings.Contains(w.Body.String(), "$secret") {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call(h, "GET", "/api/v1/workspaces/w2/api-client/requests/"+id, "root", "")
	if w.Code != 404 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call(h, "PATCH", base+"/"+id, "root", `{"name":"Two","method":"GET","url":"https://fixture.test"}`)
	if w.Code != 200 || bodyObject(t, w)["auth"] == nil {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestHTTPExecuteAndHistoryUseRealEngine(t *testing.T) {
	h := setupHTTP(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(409)
		_, _ = io.WriteString(w, `{"ok":false}`)
	}))
	defer upstream.Close()
	base := "/api/v1/workspaces/w1/api-client"
	w := call(h, "POST", base+"/execute", "root", `{"method":"GET","url":"`+upstream.URL+`"}`)
	if w.Code != 200 || bodyObject(t, w)["status"] != float64(409) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call(h, "GET", base+"/history", "root", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), upstream.URL) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call(h, "POST", "/api/v1/api-client/import-curl", "root", `{"curl":"curl -XPOST https://fixture.test --json '{}'"}`)
	if w.Code != 200 || bodyObject(t, w)["method"] != "POST" {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestHTTPBodyRejectionsAndRealEnvironmentSecrets(t *testing.T) {
	h := setupHTTP(t)
	base := "/api/v1/workspaces/w1/api-client"
	w := call(h, "POST", base+"/requests", "root", `{"name":"Q","method":4,"url":"x"}`)
	if w.Code != 422 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call(h, "POST", base+"/requests", "root", `{"name":"Q","name":"D","method":"GET","url":"x"}`)
	if w.Code != 422 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call(h, "POST", base+"/environments", "root", `{"name":"Dev","variables":{"TOKEN":"should-not-persist","x":"yes"},"secret_keys":["TOKEN"],"secret_values":{"TOKEN":"synthetic-secret"}}`)
	if w.Code != 200 || strings.Contains(w.Body.String(), "should-not-persist") || strings.Contains(w.Body.String(), "synthetic-secret") {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestHTTPHistoryMetadataAndAgentStampPreserveExtras(t *testing.T) {
	h := setupHTTP(t)
	base := "/api/v1/workspaces/w1/api-client"
	w := call(h, "POST", base+"/requests", "root", `{"name":"Q","method":"GET","url":"https://fixture.test","extras":{"docs_md":"retained"}}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	id := bodyObject(t, w)["id"].(string)
	r := httptest.NewRequest("PATCH", base+"/requests/"+id, strings.NewReader(`{"name":"Q","method":"GET","url":"https://fixture.test"}`))
	r.Header.Set("Authorization", "Bearer root")
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Otto-Session", "fixture-session")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	extras := bodyObject(t, w)["extras"].(map[string]any)
	if extras["docs_md"] != "retained" || extras["agent"] == nil {
		t.Fatal(extras)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "private response body") }))
	defer upstream.Close()
	w = call(h, "POST", base+"/execute", "root", `{"method":"GET","url":"`+upstream.URL+`"}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call(h, "GET", base+"/history/summaries", "root", "")
	if w.Code != 200 || strings.Contains(w.Body.String(), "private response body") {
		t.Fatal(w.Code, w.Body.String())
	}
	var rows []map[string]any
	if e := json.Unmarshal(w.Body.Bytes(), &rows); e != nil || len(rows) != 1 || rows[0]["source"] == nil {
		t.Fatal(rows, e)
	}
	if _, ok := rows[0]["response"]; ok {
		t.Fatal(rows)
	}
}

func TestHTTPPreservesNonNullFreeformJSONAndEmptyPatchNames(t *testing.T) {
	h := setupHTTP(t)
	base := "/api/v1/workspaces/w1/api-client"
	w := call(h, "POST", base+"/requests", "root", `{"name":"Q","method":"GET","url":"https://fixture.test","headers":{"legacy":true},"query":"legacy","auth":"opaque"}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	m := bodyObject(t, w)
	if m["auth"] != "opaque" || m["query"] != "legacy" || m["headers"].(map[string]any)["legacy"] != true {
		t.Fatal(m)
	}
	for _, resource := range []string{"collections", "environments", "automations"} {
		w = call(h, "POST", base+"/"+resource, "root", `{"name":"N"}`)
		if w.Code != 200 {
			t.Fatal(resource, w.Code, w.Body.String())
		}
		id := bodyObject(t, w)["id"].(string)
		w = call(h, "PATCH", base+"/"+resource+"/"+id, "root", `{"name":""}`)
		if w.Code != 200 || bodyObject(t, w)["name"] != "" {
			t.Fatal(resource, w.Code, w.Body.String())
		}
	}
	w = call(h, "POST", base+"/environments", "root", `{"name":"Scalar","variables":"legacy"}`)
	if w.Code != 200 || bodyObject(t, w)["variables"] != "legacy" {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestHTTPStorageGaugeCacheAndConfiguredPrune(t *testing.T) {
	h := setupHTTP(t)
	owned := h.(*handler)
	base := "/api/v1/workspaces/w1/api-client/storage"
	w := call(h, "GET", base, "viewer", "")
	if w.Code != 200 || bodyObject(t, w)["history_rows"] != float64(0) {
		t.Fatal(w.Code, w.Body.String())
	}
	err := owned.o.Store.WithWrite(context.Background(), func(tx *sql.Tx) error {
		for _, id := range []string{"a", "b", "c"} {
			if _, e := tx.Exec("INSERT INTO api_history(id,workspace_id,method,url,request_json,response_json,executed_at) VALUES(?,'w1','GET','https://fixture.test','{}','{}','2026-01-01T00:00:00Z')", id); e != nil {
				return e
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	w = call(h, "GET", base, "root", "")
	if w.Code != 200 || bodyObject(t, w)["history_rows"] != float64(0) {
		t.Fatal("60second cache", w.Code, w.Body.String())
	}
	w = call(h, "POST", base+"/prune", "viewer", "")
	if w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call(h, "POST", base+"/prune", "root", "")
	if w.Code != 200 || bodyObject(t, w)["history_rows"] != float64(3) {
		t.Fatal("default retention must preserve all", w.Code, w.Body.String())
	}
	err = owned.o.Store.WithWrite(context.Background(), func(tx *sql.Tx) error {
		_, e := tx.Exec("UPDATE workspaces SET settings_json=? WHERE id='w1'", `{"api_client":{"history_max_rows":1}}`)
		return e
	})
	if err != nil {
		t.Fatal(err)
	}
	w = call(h, "POST", base+"/prune", "root", "")
	if w.Code != 200 || bodyObject(t, w)["history_rows"] != float64(1) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call(h, "GET", base, "root", "")
	if w.Code != 200 || bodyObject(t, w)["history_bytes"] != float64(4) {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestHTTPHistorySourceHeadersPreserveSessionPrecedence(t *testing.T) {
	h := setupHTTP(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "ok") }))
	defer server.Close()
	base := "/api/v1/workspaces/w1/api-client"
	for _, c := range []struct{ session, agent string }{{"", " tool-a "}, {" session-a ", "tool-b"}} {
		r := httptest.NewRequest("POST", base+"/execute", strings.NewReader(`{"method":"GET","url":"`+server.URL+`"}`))
		r.Header.Set("Authorization", "Bearer root")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Otto-Agent", c.agent)
		r.Header.Set("X-Otto-Session", c.session)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	w := call(h, "GET", base+"/history/summaries?source=agent", "root", "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var rows []struct {
		Source struct {
			Kind      string  `json:"kind"`
			SessionID *string `json:"session_id"`
			Via       *string `json:"via"`
		}
	}
	if e := json.Unmarshal(w.Body.Bytes(), &rows); e != nil || len(rows) != 2 {
		t.Fatal(w.Body.String(), e)
	}
	seenSession, seenVia := false, false
	for _, row := range rows {
		if row.Source.Kind != "agent" {
			t.Fatal(row)
		}
		if row.Source.SessionID != nil {
			seenSession = *row.Source.SessionID == "session-a"
			if row.Source.Via != nil {
				t.Fatal(row)
			}
		} else {
			seenVia = row.Source.Via != nil && *row.Source.Via == "tool-a"
		}
	}
	if !seenSession || !seenVia {
		t.Fatal(w.Body.String())
	}
}

func TestHTTPActualChangedAndHistoryEventsFollowSuccessfulWrites(t *testing.T) {
	h := setupHTTP(t)
	owned := h.(*handler)
	subscription := owned.o.Events.Subscribe()
	defer subscription.Close()
	base := "/api/v1/workspaces/w1/api-client"
	for _, c := range []struct{ resource, kind, body string }{{"collections", "collection", `{"name":"C"}`}, {"requests", "request", `{"name":"Q","method":"GET","url":"https://fixture.test"}`}, {"environments", "environment", `{"name":"E"}`}, {"automations", "automation", `{"name":"A"}`}} {
		w := call(h, "POST", base+"/"+c.resource, "root", c.body)
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		id := bodyObject(t, w)["id"].(string)
		event, e := subscription.TryRecv()
		if e != nil {
			t.Fatal(e)
		}
		changed, ok := event.(events.ApiClientChanged)
		if !ok || changed.Kind != c.kind || changed.ID == nil || *changed.ID != id || changed.WorkspaceID != "w1" || changed.Deleted {
			t.Fatal(event)
		}
		w = call(h, "DELETE", base+"/"+c.resource+"/"+id, "root", "")
		if w.Code != 204 {
			t.Fatal(w.Code, w.Body.String())
		}
		event, e = subscription.TryRecv()
		if e != nil {
			t.Fatal(e)
		}
		changed, ok = event.(events.ApiClientChanged)
		if !ok || !changed.Deleted || changed.ID == nil || *changed.ID != id {
			t.Fatal(event)
		}
	}
	w := call(h, "POST", base+"/requests", "root", `{"name":""}`)
	if w.Code < 400 {
		t.Fatal(w.Code)
	}
	if event, e := subscription.TryRecv(); !errors.Is(e, events.ErrEmpty) {
		t.Fatal(event, e)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "ok") }))
	defer server.Close()
	w = call(h, "POST", base+"/execute", "root", `{"method":"GET","url":"`+server.URL+`"}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	event, e := subscription.TryRecv()
	if e != nil {
		t.Fatal(e)
	}
	history, ok := event.(events.ApiHistoryAppended)
	if !ok || history.WorkspaceID != "w1" || history.Source != "human" || history.EntryID == "" || history.SessionID != nil || history.RequestID != nil {
		t.Fatal(event)
	}
}

func TestHTTPHistoryInsertFailureDoesNotPublishSuccessEvent(t *testing.T) {
	h := setupHTTP(t)
	owned := h.(*handler)
	subscription := owned.o.Events.Subscribe()
	defer subscription.Close()
	e := owned.o.Store.WithWrite(context.Background(), func(tx *sql.Tx) error {
		_, e := tx.Exec("CREATE TRIGGER fixture_fail_history BEFORE INSERT ON api_history BEGIN SELECT RAISE(ABORT,'synthetic history failure'); END")
		return e
	})
	if e != nil {
		t.Fatal(e)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "ok") }))
	defer server.Close()
	w := call(h, "POST", "/api/v1/workspaces/w1/api-client/execute", "root", `{"method":"GET","url":"`+server.URL+`"}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if event, e := subscription.TryRecv(); !errors.Is(e, events.ErrEmpty) {
		t.Fatal(event, e)
	}
}
