package daemon

import (
	"context"
	"encoding/json"
	"errors"
	ws "github.com/gorilla/websocket"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/hostguard"
	"otto/internal/rooms/games"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/settings"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type gameFixture struct {
	boot        *bootFixture
	runtime     *gameRoomsRuntime
	handler     http.Handler
	tokens      *auth.Repo
	user, token string
}

func newGameFixture(t *testing.T, parent context.Context) *gameFixture {
	t.Helper()
	f := integrated(t, nil)
	user, token := seedAccount(t, f, "private-game-owner", true)
	tokens := auth.WithCache(f.store, f.app.cache)
	options := f.options.HostOptions
	options.Settings = decodedSettings{repo: settings.New(f.store)}
	guard := hostguard.New(options)
	runtime, err := composeGameRooms(parent, f.store, tokens, authRoutePolicy{store: f.store, grants: f.app.grants}, guard, f.options.apiOrigin)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := runtime.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	handler := dispatchGameRooms(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(418) }), runtime)
	return &gameFixture{f, runtime, handler, tokens, user.ID, token}
}
func (f *gameFixture) create(t *testing.T, token string) games.Credential {
	t.Helper()
	w := call(t, f.handler, "POST", "/api/v1/game-rooms", `{"name":"Host","config":{"game":"shooter","map":"isle"}}`, token, nil)
	status(t, w, 200)
	var c games.Credential
	if err := json.Unmarshal(w.Body.Bytes(), &c); err != nil || c.RoomID == "" || c.Invite == nil || c.InviteURL == nil {
		t.Fatal("missing actual credentials", err)
	}
	if w.Header().Get("Cache-Control") != "no-store" || !strings.HasPrefix(*c.InviteURL, f.boot.options.apiOrigin+"/#/game-room/") {
		t.Fatal("credential metadata")
	}
	return c
}
func TestDaemonGameRoomsActualCapabilitySocketsAndParentJoin(t *testing.T) {
	parent, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := newGameFixture(t, parent)
	viewer, token := seedAccount(t, f.boot, "private-game-view-owner", false)
	if err := f.boot.app.grants.SetGrants(context.Background(), viewer.ID, []access.Grant{{Feature: access.Agents, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	host := f.create(t, token) // Source creation needs View even though it is POST.
	body, _ := json.Marshal(map[string]string{"room_id": host.RoomID, "invite": *host.Invite, "name": "Guest"})
	joined := call(t, f.handler, "POST", "/api/v1/game-room-join", string(body), "", nil)
	status(t, joined, 200)
	var guest games.Credential
	if err := json.Unmarshal(joined.Body.Bytes(), &guest); err != nil || guest.Token == "" {
		t.Fatal("guest capability", err)
	}
	server := httptest.NewServer(f.handler)
	defer server.Close()
	dial := func(token string) (*ws.Conn, *http.Response, error) {
		d := ws.Dialer{Subprotocols: []string{"otto-game", token}}
		return d.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/ws/game-rooms/"+host.RoomID, nil)
	}
	if c, response, err := dial(f.token); err == nil {
		c.Close()
		t.Fatal("owner bearer accepted as capability")
	} else if response == nil || response.StatusCode != 401 {
		t.Fatal("wrong socket denial", err)
	} else {
		response.Body.Close()
	}
	var clients []*ws.Conn
	for _, token := range []string{host.Token, guest.Token} {
		c, _, err := dial(token)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		clients = append(clients, c)
		if c.Subprotocol() != "otto-game" {
			t.Fatal("capability leaked in protocol")
		}
		c.SetReadDeadline(time.Now().Add(3 * time.Second))
		var state map[string]any
		if err = c.ReadJSON(&state); err != nil || state["type"] != "state" {
			t.Fatal("actual room state", err)
		}
	}
	cancel()
	if err := f.runtime.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.runtime.registry.Get(host.RoomID); err == nil {
		t.Fatal("closed registry retained room")
	}
	for _, c := range clients {
		c.SetReadDeadline(time.Now().Add(time.Second))
		for {
			if _, _, err := c.ReadMessage(); err != nil {
				break
			}
		}
	}
	if err := f.boot.store.Reader.Ping(); err != nil {
		t.Fatal("borrowed state closed", err)
	}
	status(t, call(t, f.handler, "GET", "/api/v1/game-rooms/not-a-route", "", "", nil), 418)
}
func TestDaemonGameRoomsManagedPolicyPrecedesJSONOwnerClassFollowsJSON(t *testing.T) {
	f := newGameFixture(t, context.Background())
	workspace, err := workspaces.New(f.boot.store).Create(context.Background(), "private game policy", t.TempDir(), f.user)
	if err != nil {
		t.Fatal(err)
	}
	row, err := sessionsrepo.New(f.boot.store).Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: workspace.ID, Kind: sessionmodel.Agent, Provider: "shell", Title: "private game", CWD: t.TempDir(), CreatedBy: f.user, Meta: json.RawMessage(`{"read_only":true}`)})
	if err != nil {
		t.Fatal(err)
	}
	managed, _, err := f.tokens.IssueSessionAPIToken(context.Background(), f.user, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.handler, "POST", "/api/v1/game-rooms", "{", managed, nil), 403)
	if _, err = f.boot.app.sessions.UpdateMeta(context.Background(), row.ID, json.RawMessage(`{"read_only":false}`)); err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.handler, "POST", "/api/v1/game-rooms", "{", managed, nil), 400)
	status(t, call(t, f.handler, "POST", "/api/v1/game-rooms", `{"name":"Host","config":{"game":"shooter","map":"isle"}}`, managed, nil), 403)
	restricted, err := f.tokens.IssueMCPToken(context.Background(), f.user, nil)
	if err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.handler, "POST", "/api/v1/game-rooms", "{", restricted, nil), 403)
	status(t, call(t, f.handler, "POST", "/api/v1/game-rooms", "{", f.token, func(r *http.Request) { r.Host = "hostile.invalid" }), 421)
}
func TestDaemonGameRoomsCloseDeadlineJoinsOriginalBodyCallback(t *testing.T) {
	f := newGameFixture(t, context.Background())
	newBody := func() *snipsBlockedBody {
		return &snipsBlockedBody{entered: make(chan struct{}), unblock: make(chan struct{}), gate: make(chan struct{})}
	}
	denied := newBody()
	r := httptest.NewRequest("POST", "/api/v1/game-rooms", denied)
	r.Host = "localhost"
	deniedResponse := httptest.NewRecorder()
	f.handler.ServeHTTP(deniedResponse, r)
	status(t, deniedResponse, 401)
	if denied.reads.Load() != 0 || denied.closes.Load() != 0 {
		t.Fatal("rejected body touched")
	}
	body := newBody()
	gate := body.gate
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(gate) }) }
	defer release()
	r = httptest.NewRequest("POST", "/api/v1/game-rooms", body)
	r.Host = "localhost"
	r.Header.Set("Authorization", "Bearer "+f.token)
	r.Header.Set("Content-Type", "application/json")
	done := make(chan struct{})
	go func() { defer close(done); f.handler.ServeHTTP(httptest.NewRecorder(), r) }()
	select {
	case <-body.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("reader not admitted")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err := f.runtime.Close(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("false joined close", err)
	}
	select {
	case <-body.unblock:
	case <-time.After(time.Second):
		t.Fatal("original body not interrupted")
	}
	select {
	case <-done:
		t.Fatal("handler omitted callback join")
	default:
	}
	release()
	if err := f.runtime.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	<-done
	if body.closes.Load() != 1 {
		t.Fatal("body close ownership", body.closes.Load())
	}
	closedBody := newBody()
	r = httptest.NewRequest("POST", "/api/v1/game-rooms", closedBody)
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, r)
	status(t, w, 409)
	if closedBody.reads.Load() != 0 || closedBody.closes.Load() != 0 {
		t.Fatal("closed body touched")
	}
}

func TestDaemonGameRoomsConstructorRequiresAuthorityAndRefusesValidationProfile(t *testing.T) {
	store, err := featureFixtureStore(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	tokens := auth.New(store)
	policy := authRoutePolicy{store: store, grants: access.NewGrantsRepo(store)}
	guard := hostguard.New(hostguard.Options{LookupEnv: func(string) string { return "" }, LocalHostname: func(context.Context) (string, error) { return "", nil }, Settings: decodedSettings{repo: settings.New(store)}})
	for _, kind := range []string{"parent", "guard", "policy", "origin", "canceled"} {
		parent := context.Background()
		g := guard
		p := policy
		origin := "http://127.0.0.1:12345"
		switch kind {
		case "parent":
			parent = nil
		case "guard":
			g = nil
		case "policy":
			p = authRoutePolicy{}
		case "origin":
			origin = "https://example.com/not-an-origin"
		case "canceled":
			var cancel context.CancelFunc
			parent, cancel = context.WithCancel(parent)
			cancel()
		}
		runtime, err := composeGameRooms(parent, store, tokens, p, g, origin)
		if runtime != nil {
			runtime.Close(context.Background())
			t.Fatal("invalid composition accepted", kind)
		}
		if err == nil {
			t.Fatal("missing construction error", kind)
		}
	}
	dir, err := ownedStateDirectory(context.Background(), store)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "OTTO_MIGRATION_VALIDATION_ONLY"), []byte("private validation profile"), 0600); err != nil {
		t.Fatal(err)
	}
	runtime, err := composeGameRooms(context.Background(), store, tokens, policy, guard, "http://127.0.0.1:12345")
	if runtime != nil {
		runtime.Close(context.Background())
		t.Fatal("marked profile activated")
	}
	if err == nil || !strings.Contains(err.Error(), "validation-only") {
		t.Fatal("missing marker refusal", err)
	}
}
