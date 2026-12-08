package sessiontranscripthttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/access"
	"otto/internal/activityrepo"
	"otto/internal/agenttasksnudge"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/meta"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"otto/internal/transcript"
	"otto/internal/transcript/filecache"
	"otto/internal/transcript/history"
	"otto/internal/transcript/livetail"
	"otto/internal/workgraph"
	"otto/internal/workgraph/artifacts"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fixture struct {
	handler http.Handler
	repo    *sessionsrepo.Repo
	store   *state.Store
	row     sessionmodel.Session
	users   map[string]identity.User
	dir     string
	live    *livetail.Service
	bus     *events.Bus
	graph   *workgraph.Service
}

func setup(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	store, e := state.Open(ctx, filepath.Join(dir, "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { store.Close() })
	users := map[string]identity.User{}
	for _, name := range []string{"owner", "viewer", "root"} {
		u, e := identity.New(store).Create(ctx, name, "synthetic-password", name, name == "root")
		if e != nil {
			t.Fatal(e)
		}
		users[name] = u
		if e = access.NewGrantsRepo(store).SetGrants(ctx, u.ID, []access.Grant{{Feature: access.Agents, Capability: access.View}}); e != nil {
			t.Fatal(e)
		}
	}
	ws, e := workspaces.New(store).Create(ctx, "transcript fixture", t.TempDir(), users["owner"].ID)
	if e != nil {
		t.Fatal(e)
	}
	if e = workspaces.New(store).SetMember(ctx, ws.ID, users["viewer"].ID, workspaces.Viewer); e != nil {
		t.Fatal(e)
	}
	repo := sessionsrepo.New(store)
	row, e := repo.Create(ctx, sessionsrepo.NewSession{WorkspaceID: ws.ID, Kind: sessionmodel.Agent, Provider: "claude", Title: "fixture", CWD: ws.RootPath, CreatedBy: users["owner"].ID, Meta: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	bus, e := events.NewBus(32)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(bus.Close)
	home := t.TempDir()
	manager := sessionmanager.New(repo, bus, meta.NewRegistry(nil, meta.Host{LookupEnv: func(string) (string, bool) { return "", false }, ResolvesOnPath: func(string) bool { return false }}), sessionmanager.Options{DataDir: dir, Home: home, Isolated: true})
	cache := filecache.New(ctx)
	t.Cleanup(cache.Close)
	graph := workgraph.New(workgraph.NewRepo(store), bus)
	mirror, e := artifacts.New(ctx, graph)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(mirror.Close)
	live, e := livetail.New(livetail.Options{Mirror: mirror, Shutdown: ctx, Manager: manager, Events: bus, DataDir: dir})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(live.Close)
	indexer, e := history.NewIndexer(ctx, history.NewIndexRepo(store), bus, history.RootConfig{Env: transcript.RootsEnv{Isolated: true}, Home: home, DataDir: dir})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(indexer.Close)
	activity := activityrepo.New(store)
	nudger, e := agenttasksnudge.New(ctx, manager, activity, bus)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(nudger.Close)
	h, e := New(Options{Mirror: mirror, Activity: activity, Nudge: nudger, Events: bus, Index: indexer, Home: home, Live: live, Manager: manager, Sessions: repo, DataDir: dir, Roots: transcript.RootsEnv{Isolated: true}, Cache: cache, Resolve: func(r *http.Request) (auth.Context, error) {
		u := users[r.Header.Get("X-Fixture-User")]
		if u.ID == "" {
			return auth.Context{}, core.Error{Kind: core.Unauthorized}
		}
		a := auth.Context{RealUser: u, EffectiveUser: u}
		if r.Header.Get("X-Fixture-MCP") == "1" {
			a.MCPOnly = true
		}
		if scope := r.Header.Get("X-Fixture-Scope"); scope != "" {
			a.Scope = &auth.SessionScope{SessionID: row.ID, Role: auth.Editor, OTPPending: scope == "otp"}
		}
		if r.Header.Get("X-Fixture-Agent") == "1" {
			id := "synthetic-agent-credential"
			a.ManagedSessionID = &id
		}
		return a, nil
	}, Policy: NewPolicy(store, func(*http.Request, auth.Context, string) error { return nil })})
	if e != nil {
		t.Fatal(e)
	}
	return &fixture{handler: h, repo: repo, store: store, row: row, users: users, dir: dir, live: live, bus: bus, graph: graph}
}
func (f *fixture) get(t *testing.T, user, path string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest("GET", path, nil)
	r.Header.Set("X-Fixture-User", user)
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, r)
	return w
}
func TestRealLookupAndUnavailable(t *testing.T) {
	f := setup(t)
	w := f.get(t, "owner", "/api/v1/sessions/e2e-probe/transcript")
	if w.Code != 404 || w.Header().Get("Content-Type") != "application/json" || w.Body.String() != `{"code":"not_found","message":"not found: session"}` {
		t.Fatalf("lookup %d %s", w.Code, w.Body.String())
	}
	w = f.get(t, "owner", "/api/v1/sessions/"+f.row.ID+"/transcript")
	var got transcript.Transcript
	if e := json.Unmarshal(w.Body.Bytes(), &got); e != nil {
		t.Fatal(e)
	}
	if w.Code != 200 || got.UnavailableReason == nil || *got.UnavailableReason != transcript.NoProviderSessionID || len(got.Turns) != 0 {
		t.Fatalf("unavailable %d %s", w.Code, w.Body.String())
	}
}
func TestActualPersistedFileOutsideWorkspaceAndGate(t *testing.T) {
	f := setup(t)
	path := filepath.Join(t.TempDir(), "synthetic.jsonl")
	raw := "{\"type\":\"user\",\"sessionId\":\"fixture-native\",\"message\":{\"role\":\"user\",\"content\":\"hello source fold\"}}\n"
	if e := os.WriteFile(path, []byte(raw), 0600); e != nil {
		t.Fatal(e)
	}
	if e := f.repo.SetTranscriptPath(context.Background(), f.row.ID, path); e != nil {
		t.Fatal(e)
	}
	url := "/api/v1/sessions/" + f.row.ID + "/transcript"
	w := f.get(t, "owner", url)
	var got transcript.Transcript
	json.Unmarshal(w.Body.Bytes(), &got)
	if w.Code != 200 || len(got.Turns) != 1 || !strings.Contains(w.Body.String(), "hello source fold") {
		t.Fatalf("fold %d %s", w.Code, w.Body.String())
	}
	if w = f.get(t, "viewer", url); w.Code != 403 {
		t.Fatalf("owner gate %d %s", w.Code, w.Body.String())
	}
	if w = f.get(t, "root", url); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if e := access.NewGrantsRepo(f.store).SetGrants(context.Background(), f.users["owner"].ID, nil); e != nil {
		t.Fatal(e)
	}
	if w = f.get(t, "owner", url); w.Code != 403 {
		t.Fatalf("feature gate %d %s", w.Code, w.Body.String())
	}
}
func TestQueryAndMethods(t *testing.T) {
	f := setup(t)
	url := "/api/v1/sessions/" + f.row.ID + "/transcript"
	for _, q := range []string{"?before=bad", "?before=-1", "?limit=-1", "?limit=18446744073709551616", "?before=1&before=2", "?limit=1&limit=2"} {
		w := f.get(t, "owner", url+q)
		if w.Code != 400 {
			t.Fatalf("%s %d %s", q, w.Code, w.Body.String())
		}
	}
	r := httptest.NewRequest("DELETE", url, nil)
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, r)
	if w.Code != 405 || w.Header().Get("Allow") != "GET,HEAD" {
		t.Fatal(w.Code, w.Header())
	}
}

func TestInactiveGETReusesRealTailFold(t *testing.T) {
	f := setup(t)
	path := filepath.Join(t.TempDir(), "native.jsonl")
	os.WriteFile(path, []byte("{\"type\":\"user\",\"message\":{\"content\":\"initial\"}}\n"), 0600)
	f.repo.SetTranscriptPath(context.Background(), f.row.ID, path)
	f.live.Touch(f.row, transcript.ProviderClaude, path)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if f.live.Page(ctx, f.row.ID, transcript.ProviderClaude, path, nil, 60, true) == nil {
		t.Fatal("initial did not settle")
	}
	file, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	file.WriteString("{\"type\":\"user\",\"message\":{\"content\":\"not polled yet\"}}\n")
	file.Close()
	w := f.get(t, "owner", "/api/v1/sessions/"+f.row.ID+"/transcript")
	var page transcript.Transcript
	json.Unmarshal(w.Body.Bytes(), &page)
	if w.Code != 200 || len(page.Turns) != 1 || strings.Contains(w.Body.String(), "not polled yet") {
		t.Fatalf("inactive live reuse %d %s", w.Code, w.Body.String())
	}
}

func TestTouchAndWorkspaceTouchUseActualManager(t *testing.T) {
	f := setup(t)
	for _, target := range []string{"/api/v1/sessions/" + f.row.ID + "/transcript/touch?view=true", "/api/v1/workspaces/" + f.row.WorkspaceID + "/transcript/touch"} {
		r := httptest.NewRequest("POST", target, nil)
		r.Header.Set("X-Fixture-User", "owner")
		w := httptest.NewRecorder()
		f.handler.ServeHTTP(w, r)
		if strings.Contains(target, "workspaces") {
			if w.Code != 200 || w.Body.String() != `{"armed":0}` {
				t.Fatalf("workspace %d %s", w.Code, w.Body.String())
			}
		} else if w.Code != 204 {
			t.Fatalf("touch %d %s", w.Code, w.Body.String())
		}
	}
	r := httptest.NewRequest("POST", "/api/v1/sessions/"+f.row.ID+"/transcript/touch?view=1", nil)
	r.Header.Set("X-Fixture-User", "owner")
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, r)
	if w.Code != 400 {
		t.Fatalf("bad bool %d %s", w.Code, w.Body.String())
	}
}
func TestImageAndFullToolFromRealFold(t *testing.T) {
	f := setup(t)
	path := filepath.Join(t.TempDir(), "fixture.jsonl")
	raw := "{\"type\":\"user\",\"message\":{\"content\":[{\"type\":\"image\",\"source\":{\"type\":\"base64\",\"media_type\":\"image/png\",\"data\":\"aGVsbG8=\"}}]}}\n" + "{\"type\":\"assistant\",\"message\":{\"content\":[{\"type\":\"tool_use\",\"id\":\"fixture-tool\",\"name\":\"Bash\",\"input\":{\"command\":\"echo fixture\"}}]}}\n" + "{\"type\":\"user\",\"message\":{\"content\":[{\"type\":\"tool_result\",\"tool_use_id\":\"fixture-tool\",\"content\":\"actual stored result\"}]}}\n"
	os.WriteFile(path, []byte(raw), 0600)
	f.repo.SetTranscriptPath(context.Background(), f.row.ID, path)
	url := "/api/v1/sessions/" + f.row.ID
	w := f.get(t, "owner", url+"/transcript")
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	w = f.get(t, "owner", url+"/transcript/images/"+transcript.ImageID("aGVsbG8="))
	if w.Code != 200 || w.Body.String() != "hello" || w.Header().Get("Content-Type") != "image/png" || w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("Content-Security-Policy") != "sandbox; default-src 'none'" || w.Header().Get("X-Frame-Options") != "DENY" {
		t.Fatalf("image %d %s %v", w.Code, w.Body.String(), w.Header())
	}
	w = f.get(t, "owner", url+"/transcript/tool/fixture-tool")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "actual stored result") {
		t.Fatalf("tool %d %s", w.Code, w.Body.String())
	}
	w = f.get(t, "owner", url+"/transcript/tool/absent")
	if w.Code != 404 || !strings.Contains(w.Body.String(), "tool call not found") {
		t.Fatalf("missing tool %d %s", w.Code, w.Body.String())
	}
	w = f.get(t, "owner", url+"/artifacts")
	if w.Code != 200 {
		t.Fatalf("artifacts %d %s", w.Code, w.Body.String())
	}
}

func TestArtifactsSortNewestStablyWithNullLast(t *testing.T) {
	a, b := "2026-01-01", "2026-02-01"
	in := []transcript.Artifact{{ID: "null"}, {ID: "old", ProducedAt: &a}, {ID: "new-a", ProducedAt: &b}, {ID: "new-b", ProducedAt: &b}}
	got := newestFirst(in)
	for i, want := range []string{"new-a", "new-b", "old", "null"} {
		if got[i].ID != want {
			t.Fatalf("order %+v", got)
		}
	}
	if in[0].ID != "null" {
		t.Fatal("mutated shared snapshot")
	}
}

func TestHEADSuppressesExtractorRejectionBody(t *testing.T) {
	f := setup(t)
	r := httptest.NewRequest("HEAD", "/api/v1/sessions/"+f.row.ID+"/transcript?limit=no", nil)
	r.Header.Set("X-Fixture-User", "root")
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, r)
	if w.Code != 400 || w.Body.Len() != 0 || w.Header().Get("Content-Length") == "" {
		t.Fatalf("HEAD rejection %d %q %v", w.Code, w.Body.String(), w.Header())
	}
}

func TestArtifactBytesFromOpaqueFoldedID(t *testing.T) {
	f := setup(t)
	file := filepath.Join(f.row.CWD, "report.html")
	os.WriteFile(file, []byte("<html>synthetic fixture</html>"), 0600)
	path := filepath.Join(t.TempDir(), "source.jsonl")
	raw, _ := json.Marshal(map[string]any{"type": "assistant", "message": map[string]any{"content": []any{map[string]any{"type": "tool_use", "id": "fixture-write", "name": "Write", "input": map[string]any{"file_path": file, "content": "synthetic fixture"}}}}})
	os.WriteFile(path, append(raw, '\n'), 0600)
	f.repo.SetTranscriptPath(context.Background(), f.row.ID, path)
	base := "/api/v1/sessions/" + f.row.ID
	w := f.get(t, "owner", base+"/artifacts")
	var arts []transcript.Artifact
	json.Unmarshal(w.Body.Bytes(), &arts)
	if w.Code != 200 || len(arts) != 1 {
		t.Fatalf("real artifact %d %s", w.Code, w.Body.String())
	}
	w = f.get(t, "owner", base+"/artifacts/"+arts[0].ID)
	if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment;") || w.Body.String() != "<html>synthetic fixture</html>" {
		t.Fatalf("artifact bytes %d %s %v", w.Code, w.Body.String(), w.Header())
	}
	w = f.get(t, "owner", base+"/artifacts/unknown")
	if w.Code != 404 || !strings.Contains(w.Body.String(), "artifact not found") {
		t.Fatalf("missing %d %s", w.Code, w.Body.String())
	}
}

func TestHEADKeepsSourceExactMethodFeatureRequirement(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	row, e := f.repo.Create(ctx, sessionsrepo.NewSession{WorkspaceID: f.row.WorkspaceID, Kind: sessionmodel.Agent, Provider: "claude", Title: "Viewer's own fixture", CWD: f.row.CWD, CreatedBy: f.users["viewer"].ID, Meta: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	path := "/api/v1/sessions/" + row.ID + "/transcript"
	if w := f.get(t, "viewer", path); w.Code != 200 {
		t.Fatalf("View GET %d %s", w.Code, w.Body.String())
	}
	head := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest("HEAD", path, nil)
		r.Header.Set("X-Fixture-User", "viewer")
		w := httptest.NewRecorder()
		f.handler.ServeHTTP(w, r)
		return w
	}
	w := head()
	if w.Code != 403 || w.Body.Len() != 0 {
		t.Fatalf("View-only HEAD %d %s", w.Code, w.Body.String())
	}
	access.NewGrantsRepo(f.store).SetGrants(ctx, f.users["viewer"].ID, []access.Grant{{Feature: access.Agents, Capability: access.Edit}})
	w = head()
	if w.Code != 200 || w.Body.Len() != 0 || w.Header().Get("Content-Length") == "" {
		t.Fatalf("Edit HEAD %d %s %v", w.Code, w.Body.String(), w.Header())
	}
}

func TestTranscriptSurfaceRejectsMCPAndSameSessionScopedCredentials(t *testing.T) {
	f := setup(t)
	for _, tt := range []struct{ header, value, message string }{{"X-Fixture-MCP", "1", "mcp-restricted token"}, {"X-Fixture-Scope", "same", "share token is scoped to a single session"}, {"X-Fixture-Scope", "otp", "share requires email-OTP verification"}} {
		for _, path := range []string{"/api/v1/sessions/" + f.row.ID + "/transcript", "/api/v1/workspaces/" + f.row.WorkspaceID + "/history/page"} {
			r := httptest.NewRequest("GET", path, nil)
			r.Header.Set("X-Fixture-User", "root")
			r.Header.Set(tt.header, tt.value)
			w := httptest.NewRecorder()
			f.handler.ServeHTTP(w, r)
			if w.Code != 403 || !strings.Contains(w.Body.String(), tt.message) {
				t.Fatalf("%s %d %s", tt.header, w.Code, w.Body.String())
			}
		}
	}
}

func TestArtifactListMirrorsActualWorkgraphItem(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	item, err := f.graph.Record(ctx, workgraph.WorkItemUpsert{WorkspaceID: f.row.WorkspaceID, Kind: workgraph.KindSession, SourceID: f.row.ID, Title: "session", Status: workgraph.StatusRunning, OwnerKind: workgraph.ActorUser, RiskLevel: workgraph.RiskMedium})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "source.jsonl")
	raw := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"write","name":"Write","input":{"file_path":"/private/synthetic-report.md","content":"fixture"}}]}}` + "\n"
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	if err := f.repo.SetTranscriptPath(ctx, f.row.ID, path); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		w := f.get(t, "owner", "/api/v1/sessions/"+f.row.ID+"/artifacts")
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	end := time.Now().Add(2 * time.Second)
	for {
		arts, err := f.graph.Repo().ArtifactsFor(ctx, item.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(arts) == 1 {
			if arts[0].Reference == nil || *arts[0].Reference != "/private/synthetic-report.md" {
				t.Fatal(arts)
			}
			return
		}
		if time.Now().After(end) {
			t.Fatalf("persisted mirrored artifacts %v", arts)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
