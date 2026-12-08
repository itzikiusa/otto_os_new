package memoryhttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/memory"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"testing"
)

type fixture struct {
	h      *Handler
	s      *memory.Service
	store  *state.Store
	tokens map[string]string
}

func privateFixture(t *testing.T) fixture {
	t.Helper()
	store, e := state.Open(context.Background(), filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { store.Close() })
	for _, q := range []string{`INSERT INTO users(id,username,password_hash,created_at)VALUES('alice','alice','','2026-10-01T00:00:00Z'),('bob','bob','','2026-10-01T00:00:00Z'),('viewer','viewer','','2026-10-01T00:00:00Z'),('root','root','','2026-10-01T00:00:00Z')`, `UPDATE users SET is_root=1 WHERE id='root'`, `INSERT INTO workspaces(id,name,root_path,created_at)VALUES('ws','ws','/private','2026-10-01T00:00:00Z'),('other','other','/private','2026-10-01T00:00:00Z')`, `INSERT INTO workspace_members(workspace_id,user_id,role)VALUES('ws','alice','editor'),('ws','bob','editor'),('ws','viewer','viewer')`} {
		if _, e = store.Writer.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	s, e := memory.New(store)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(s.Close)
	credentials := auth.New(store)
	tokens := map[string]string{}
	for _, id := range []string{"alice", "bob", "viewer", "root"} {
		tokens[id], e = credentials.Issue(context.Background(), id)
		if e != nil {
			t.Fatal(e)
		}
	}
	h, e := New(Options{Memory: s, Store: store, Resolve: func(r *http.Request) (auth.Context, error) {
		return credentials.Authenticate(r.Context(), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	}, Guard: func(r *http.Request, a auth.Context, pattern string) error {
		if r.Header.Get("X-Test-Host-Deny") == "yes" {
			return core.Error{Kind: core.Forbidden, Detail: "host denied"}
		}
		return nil
	}})
	if e != nil {
		t.Fatal(e)
	}
	return fixture{h, s, store, tokens}
}
func (f fixture) req(t *testing.T, who, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if who != "" {
		r.Header.Set("Authorization", "Bearer "+f.tokens[who])
	}
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}
func bodyOf(visibility, body string) string {
	b, _ := json.Marshal(map[string]any{"scope": "workspace", "kind": "fact", "title": "note", "body": body, "source_kind": "manual", "visibility": visibility})
	return string(b)
}
func TestSourceTeamSharesOneMemoryAcrossInstances(t *testing.T) {
	f := privateFixture(t)
	host := httptest.NewServer(f.h)
	defer host.Close()
	alice, e := memory.NewRemote(f.store, host.URL, f.tokens["alice"])
	if e != nil {
		t.Fatal(e)
	}
	defer alice.Close()
	bob, e := memory.NewRemote(f.store, host.URL, f.tokens["bob"])
	if e != nil {
		t.Fatal(e)
	}
	defer bob.Close()
	n := memory.DefaultNewMemory()
	n.Scope = memory.Workspace
	n.Kind = "fact"
	n.Title = "note"
	n.SourceKind = "manual"
	n.Body = "settlement runs nightly at 02:00 UTC"
	if _, e = alice.Save(context.Background(), "ws", "ignored", []memory.NewMemory{n}); e != nil {
		t.Fatal(e)
	}
	n.Visibility = "private"
	n.Body = "alice private todo about settlement"
	if _, e = alice.Save(context.Background(), "ws", "ignored", []memory.NewMemory{n}); e != nil {
		t.Fatal(e)
	}
	text := "settlement nightly"
	hits, e := bob.Search(context.Background(), "ws", memory.MemoryQuery{Text: &text, Mode: memory.Hybrid, K: 10})
	if e != nil {
		t.Fatal(e)
	}
	shared, private := false, false
	for _, h := range hits {
		shared = shared || strings.Contains(h.Memory.Body, "nightly at 02:00")
		private = private || strings.Contains(h.Memory.Body, "private todo")
	}
	if !shared {
		t.Fatal("bob should see alice's SHARED memory across instances")
	}
	if private {
		t.Fatal("bob must NOT see alice's private memory")
	}
	text = "settlement"
	all, e := f.s.Search(context.Background(), "ws", memory.MemoryQuery{Text: &text, Mode: memory.Keyword, K: 10})
	if e != nil {
		t.Fatal(e)
	}
	if len(all) < 2 {
		t.Fatal("host holds both memories", all)
	}
}
func TestMemoryHTTPSourceRoutesVisibilityPatchDeleteGraphAndIngest(t *testing.T) {
	f := privateFixture(t)
	w := f.req(t, "alice", "POST", "/api/v1/workspaces/ws/memories", bodyOf("shared", "settlement searchable body"))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var m memory.Memory
	if e := json.Unmarshal(w.Body.Bytes(), &m); e != nil {
		t.Fatal(e)
	}
	if m.Collection != "product" || m.RecordType != "item" {
		t.Fatal(m)
	}
	base := "/api/v1/workspaces/ws/memories/" + m.ID
	for _, tc := range []struct {
		who, method, path, body string
		status                  int
	}{{"bob", "GET", base, "", 200}, {"alice", "PATCH", base, `{"title":"updated","body":"fresh lexical needle"}`, 200}, {"alice", "POST", "/api/v1/workspaces/ws/memory/search", `{"text":"fresh lexical needle"}`, 200}, {"alice", "POST", "/api/v1/workspaces/ws/memory/recall", `{"story_id":"story","focus":"needle","token_budget":30}`, 200}, {"alice", "POST", "/api/v1/workspaces/ws/memory/ingest-text", `{"path":"file.go","content":"real code chunk"}`, 200}, {"alice", "POST", "/api/v1/workspaces/ws/memory/import-graph", `{"graph":{"nodes":[{"id":"a","label":"A"},{"id":"b","label":"B"}],"edges":[{"source":"a","target":"b","rel":"calls"}]}}`, 200}, {"alice", "GET", "/api/v1/workspaces/ws/memory/graph?collection=code", "", 200}, {"bob", "GET", base + "/links", "", 200}, {"viewer", "PATCH", base, `{"title":"denied"}`, 403}, {"alice", "DELETE", base, "", 204}, {"alice", "GET", base, "", 200}} {
		w = f.req(t, tc.who, tc.method, tc.path, tc.body)
		if w.Code != tc.status {
			t.Fatal(tc, w.Code, w.Body.String())
		}
	}
	graph, e := f.s.GraphVisible(context.Background(), "ws", nil, nil)
	if e != nil {
		t.Fatal(e)
	}
	var entity string
	for _, n := range graph.Nodes {
		if n.Kind == "entity" {
			entity = n.ID
			break
		}
	}
	if entity == "" {
		t.Fatal(graph)
	}
	w = f.req(t, "alice", "GET", "/api/v1/workspaces/ws/memory/entities/"+entity+"/graph", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"neighbors":[{`) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.req(t, "alice", "POST", "/api/v1/workspaces/ws/memories", bodyOf("private", "alice-only"))
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	_ = json.Unmarshal(w.Body.Bytes(), &m)
	privatePath := "/api/v1/workspaces/ws/memories/" + m.ID
	for _, method := range []string{"GET", "PATCH", "DELETE"} {
		body := ""
		if method == "PATCH" {
			body = `{"title":"steal"}`
		}
		w = f.req(t, "bob", method, privatePath, body)
		if w.Code != 404 {
			t.Fatal(method, w.Code, w.Body.String())
		}
	}
	w = f.req(t, "root", "GET", privatePath, "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestMemoryHTTPSourceExtractionRoleOrderingAndLimits(t *testing.T) {
	f := privateFixture(t)
	path := "/api/v1/workspaces/ws/memories"
	for _, tc := range []struct {
		who, method, path, body string
		status                  int
	}{{"", "GET", path, "", 401}, {"alice", "GET", "/api/v1/workspaces/other/memories", "", 403}, {"viewer", "POST", path, `{"scope":"workspace"}`, 422}, {"viewer", "POST", path, bodyOf("shared", "body"), 403}, {"alice", "POST", path, `{"scope":"workspace","scope":"story","kind":"fact","title":"x","body":"b","source_kind":"manual"}`, 422}, {"alice", "POST", path, `{"scope":"workspace","kind":"fact","title":"x","body":"b","source_kind":"manual","future":{"x":1e400,"s":"\ud800"}}`, 200}, {"alice", "POST", path, `{"scope":"workspace","kind":"fact","title":"x","body":"b","source_kind":"manual","tags":null}`, 422}, {"alice", "GET", path + "?include_inactive=maybe", "", 400}, {"alice", "GET", path + "?limit=1.0", "", 400}, {"alice", "PUT", path, "", 405}, {"alice", "GET", path + "/unknown/extra", "", 404}} {
		w := f.req(t, tc.who, tc.method, tc.path, tc.body)
		if w.Code != tc.status {
			t.Fatal(tc, w.Code, w.Body.String())
		}
	}
	r := httptest.NewRequest("POST", path, strings.NewReader(bodyOf("shared", "b")))
	r.Header.Set("Authorization", "Bearer "+f.tokens["alice"])
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	if w.Code != 415 {
		t.Fatal(w.Code)
	}
	w = f.req(t, "alice", "POST", path, bodyOf("shared", strings.Repeat("x", 2*1024*1024)))
	if w.Code != 413 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.req(t, "alice", "HEAD", path, "")
	if w.Code != 200 || w.Body.Len() != 0 || w.Header().Get("Content-Length") == "" {
		t.Fatal(w.Code, w.Body.String(), w.Header())
	}
}

func TestMemoryHTTPSourceNumericKindsEnumsAndQueryMessages(t *testing.T) {
	f := privateFixture(t)
	path := "/api/v1/workspaces/ws/memories"
	for _, body := range []string{`{"scope":{"workspace":null},"kind":"fact","title":"map scope","body":"map enum scope","source_kind":"manual","confidence":1e39}`, `["product","item","workspace",null,"fact","positional","positional body",[],[],"manual",null,[],null,null,"shared"]`} {
		w := f.req(t, "alice", "POST", path, body)
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	for _, tc := range []struct{ query, message string }{{"limit=no", "limit: invalid digit found in string"}, {"limit=", "limit: cannot parse integer from empty string"}, {"limit=9223372036854775808", "limit: number too large to fit in target type"}, {"limit=-9223372036854775809", "limit: number too small to fit in target type"}, {"limit=1&limit=2", "duplicate field `limit`"}, {"include_inactive=no", "include_inactive: provided string was not `true` or `false`"}} {
		w := f.req(t, "alice", "GET", path+"?"+tc.query, "")
		if w.Code != 400 || w.Body.String() != "Failed to deserialize query string: "+tc.message {
			t.Fatal(tc, w.Code, w.Body.String())
		}
	}
	w := f.req(t, "alice", "POST", "/api/v1/workspaces/ws/memory/search", `{"mode":{"keyword":null},"viewer":{"ignored":1e400}}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
}
