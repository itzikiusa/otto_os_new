package sessionhttp

import (
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/agentpolicy"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/hostguard"
	"otto/internal/identity"
	"otto/internal/meta"
	"otto/internal/orderedjson"
	"otto/internal/rooms/session"
	"otto/internal/rooms/session/recap"
	"otto/internal/secrets"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/settings"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type settingsValue struct{ repo *settings.SettingsRepo }

func (s settingsValue) Get(ctx context.Context, key string) (any, error) {
	raw, e := s.repo.Get(ctx, key)
	if e != nil || raw == nil {
		return nil, e
	}
	return orderedjson.Decode(raw)
}

type fixture struct {
	h                                              *Server
	server                                         *httptest.Server
	service                                        *session.Service
	store                                          *state.Store
	auth                                           *auth.Repo
	owner, other, token, otherToken, dataDir, home string
}

func setup(t *testing.T) fixture {
	t.Helper()
	ctx := context.Background()
	dataDir, home := t.TempDir(), t.TempDir()
	store, e := state.Open(ctx, filepath.Join(dataDir, "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { store.Close() })
	owner, e := identity.New(store).Create(ctx, "owner", "unused", "Owner", true)
	if e != nil {
		t.Fatal(e)
	}
	other, e := identity.New(store).Create(ctx, "other", "unused", "Other", true)
	if e != nil {
		t.Fatal(e)
	}
	repo := auth.New(store)
	token, e := repo.Issue(ctx, owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	otherToken, e := repo.Issue(ctx, other.ID)
	if e != nil {
		t.Fatal(e)
	}
	bus, e := events.NewBus(128)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(bus.Close)
	providers := meta.NewRegistry(nil, meta.Host{LookupEnv: func(key string) (string, bool) {
		if key == "HOME" {
			return home, true
		}
		return "", false
	}, ResolvesOnPath: func(string) bool { return false }})
	manager := sessionmanager.New(sessionsrepo.New(store), bus, providers, sessionmanager.Options{DataDir: dataDir, Home: home, Isolated: true, Settings: settingsValue{settings.New(store)}})
	t.Cleanup(func() { _, _, _ = manager.ShutdownForRestart(ctx) })
	service, e := session.NewService(session.ServiceOptions{Store: store, Manager: manager, Registry: session.NewRegistry(), Secrets: secrets.NewFileStore(dataDir), DataDir: dataDir, BaseURL: "http://127.0.0.1:7700"})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = service.Close(ctx) })
	policy, e := agentpolicy.New(agentpolicy.Options{Store: store, Events: bus, BootID: "private-session-room-http"})
	if e != nil {
		t.Fatal(e)
	}
	requestGuard := func(r *http.Request, a auth.Context, pattern string) error {
		if agentpolicy.ReadOnlyRouteAllowed(r.Method, r.URL.Path) {
			return nil
		}
		sid := a.ManagedSessionID
		if sid == nil {
			sid = a.MCPSessionID
		}
		if sid == nil {
			return nil
		}
		readOnly := policy.SessionReadOnly(r.Context(), *sid)
		if readOnly == nil || *readOnly {
			return core.Error{Kind: core.Forbidden, Detail: "this agent session is read-only: it may read but not change anything"}
		}
		return nil
	}
	guard := hostguard.New(hostguard.Options{LookupEnv: func(string) string { return "" }, LocalHostname: func(context.Context) (string, error) { return "", nil }})
	h, e := New(Options{Store: store, Auth: repo, Service: service, HostGuard: guard, RequestGuard: requestGuard})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = h.Close(ctx) })
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)
	return fixture{h, server, service, store, repo, owner.ID, other.ID, token, otherToken, dataDir, home}
}
func request(t *testing.T, f fixture, method, path, token, body string, status int) []byte {
	t.Helper()
	r, e := http.NewRequest(method, f.server.URL+path, strings.NewReader(body))
	if e != nil {
		t.Fatal(e)
	}
	r.Header.Set("Content-Type", "application/json")
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	res, e := f.server.Client().Do(r)
	if e != nil {
		t.Fatal(e)
	}
	defer res.Body.Close()
	b, e := io.ReadAll(res.Body)
	if e != nil {
		t.Fatal(e)
	}
	if res.StatusCode != status {
		t.Fatalf("status %d want %d, private body length %d", res.StatusCode, status, len(b))
	}
	return b
}
func TestPublicJoinIsStrictAndSingleUseWithoutBearerAuthority(t *testing.T) {
	f := setup(t)
	host, e := f.service.Registry().Create("session", f.owner, "Host", "Session", "shell")
	if e != nil {
		t.Fatal(e)
	}
	invite, e := f.service.Registry().Invite(host.RoomID, f.owner, session.Viewer)
	if e != nil {
		t.Fatal(e)
	}
	body, _ := json.Marshal(map[string]string{"room_id": host.RoomID, "invite": invite, "name": "Guest"})
	raw := request(t, f, "POST", "/api/v1/room-join", "", string(body), 200)
	var c session.Credential
	if e = json.Unmarshal(raw, &c); e != nil || c.RoomID != host.RoomID || c.Token == "" {
		t.Fatal("credential shape mismatch")
	}
	request(t, f, "POST", "/api/v1/room-join", "", string(body), 401)
	request(t, f, "POST", "/api/v1/room-join", "", `{"room_id":"x","invite":"x","name":"Guest","unknown":true}`, 422)
	request(t, f, "GET", "/api/v1/rooms", c.Token, "", 401)
}
func TestSourceExtractorOrderUTF8OwnerAndSettingsStrictness(t *testing.T) {
	f := setup(t)
	request(t, f, "POST", "/api/v1/sessions/%FF/room", "", `{`, 401)
	request(t, f, "POST", "/api/v1/sessions/%FF/room", f.token, `{`, 400)
	request(t, f, "POST", "/api/v1/sessions/missing/room", f.token, `{`, 400)
	request(t, f, "POST", "/api/v1/sessions/missing/room", f.token, `{"name":"Host"}`, 404)
	request(t, f, "PUT", "/api/v1/room-recap-settings", f.token, `{"whisper_executable":"","whisper_model":"","language":"he","threads":2.0}`, 422)
	request(t, f, "GET", "/api/v1/room-recap-settings", f.token, "", 200)
	if b := request(t, f, "HEAD", "/api/v1/rooms", f.token, "", 200); len(b) != 0 {
		t.Fatal("HEAD body was not suppressed")
	}
}
func TestRecapRevisionHTTPSourceOwnerAndExternalDraftChanges(t *testing.T) {
	f := setup(t)
	disk, e := recap.OpenStore(filepath.Join(f.dataDir, "room-recaps"))
	if e != nil {
		t.Fatal(e)
	}
	defer disk.Close(context.Background())
	id := uuid.NewString()
	a, e := disk.Create(recap.Metadata{ID: id, OwnerID: f.owner, RoomID: "synthetic-room", SessionID: "synthetic-session", SessionTitle: "Revision fixture", CreatedAt: "2026-10-05T00:00:00Z", UpdatedAt: "2026-10-05T00:00:00Z", Status: recap.Stopped, CaptureEpoch: 2, QuotaBytes: recap.Quota, SummaryStatus: recap.SummaryReady})
	if e != nil {
		t.Fatal(e)
	}
	draft := func(text string) recap.Draft {
		return recap.Draft{Overview: text, Decisions: []string{}, Actions: []string{}, OpenQuestions: []string{}, Coverage: []string{}, SourceEventIDs: []uint64{}}
	}
	if e = a.WriteDraft(draft("original")); e != nil {
		t.Fatal(e)
	}
	base := "/api/v1/room-recaps/" + id
	raw := request(t, f, "GET", base, f.token, "", 200)
	if !strings.Contains(string(raw), `"overview":"original"`) {
		t.Fatal("control detail missing draft")
	}
	initial := request(t, f, "GET", base+"/revision", f.token, "", 200)
	var v map[string]json.RawMessage
	if e = json.Unmarshal(initial, &v); e != nil || v["draft"] != nil || v["events"] != nil || len(initial) >= 4096 {
		t.Fatal("revision carried bodies")
	}
	for i := 0; i < 15; i++ {
		if string(request(t, f, "GET", base+"/revision", f.token, "", 200)) != string(initial) {
			t.Fatal("unchanged polling changed revision")
		}
	}
	request(t, f, "GET", base+"/revision", f.otherToken, "", 403)
	request(t, f, "GET", base+"/revision", "invalid", "", 401)
	path := filepath.Join(f.dataDir, "room-recaps", id, "draft.json")
	info, e := os.Stat(path)
	if e != nil {
		t.Fatal(e)
	}
	replacement := filepath.Join(f.dataDir, "room-recaps", id, "replacement.json")
	body, _ := json.Marshal(draft("replaced"))
	if e = os.WriteFile(replacement, body, 0600); e != nil {
		t.Fatal(e)
	}
	if e = os.Chtimes(replacement, info.ModTime(), info.ModTime()); e != nil {
		t.Fatal(e)
	}
	if e = os.Rename(replacement, path); e != nil {
		t.Fatal(e)
	}
	changed := request(t, f, "GET", base+"/revision", f.token, "", 200)
	if string(changed) == string(initial) {
		t.Fatal("same-size replacement missed")
	}
	if !strings.Contains(string(request(t, f, "GET", base, f.token, "", 200)), `"overview":"replaced"`) {
		t.Fatal("replacement detail missing")
	}
	body, _ = json.Marshal(draft("rewritte"))
	if e = os.WriteFile(path, body, 0600); e != nil {
		t.Fatal(e)
	}
	if e = os.Chtimes(path, info.ModTime(), info.ModTime().Add(time.Second)); e != nil {
		t.Fatal(e)
	}
	rewritten := request(t, f, "GET", base+"/revision", f.token, "", 200)
	if string(rewritten) == string(changed) {
		t.Fatal("in-place rewrite missed")
	}
	if e = os.Remove(path); e != nil {
		t.Fatal(e)
	}
	removed := request(t, f, "GET", base+"/revision", f.token, "", 200)
	var final map[string]json.RawMessage
	_ = json.Unmarshal(removed, &final)
	if string(final["draft_revision"]) != "null" || string(final["events_revision"]) != string(v["events_revision"]) {
		t.Fatal("removal changed unrelated events or retained draft")
	}
	var detail map[string]json.RawMessage
	_ = json.Unmarshal(request(t, f, "GET", base, f.token, "", 200), &detail)
	if string(detail["draft"]) != "null" {
		t.Fatal("removed draft retained detail")
	}

}
