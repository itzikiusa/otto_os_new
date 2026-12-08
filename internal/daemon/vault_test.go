package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/identity"
	"otto/internal/state"
	"otto/internal/vault"
	"otto/internal/workspaces"
)

type composedVaultFixture struct {
	runtime          *vaultRuntime
	store            *state.Store
	handler          http.Handler
	home, root, base string
	tokens           map[string]string
}

func newComposedVaultFixture(t *testing.T) *composedVaultFixture {
	t.Helper()
	ctx := context.Background()
	home := t.TempDir()
	store, err := state.Open(ctx, filepath.Join(t.TempDir(), "otto.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	repo := auth.New(store)
	users := map[string]identity.User{}
	tokens := map[string]string{}
	for _, name := range []string{"root", "editor", "viewer"} {
		user, e := identity.New(store).Create(ctx, name, "private fixture", name, name == "root")
		if e != nil {
			t.Fatal(e)
		}
		users[name] = user
		token, _, e := repo.IssueAPIToken(ctx, user.ID, nil)
		if e != nil {
			t.Fatal(e)
		}
		tokens[name] = token
		if name != "root" {
			cap := access.Edit
			if name == "viewer" {
				cap = access.View
			}
			if e = access.NewGrantsRepo(store).SetGrants(ctx, user.ID, []access.Grant{{Feature: access.Product, Capability: cap}}); e != nil {
				t.Fatal(e)
			}
		}
	}
	ws, err := workspaces.New(store).Create(ctx, "Private Vault HTTP", t.TempDir(), users["editor"].ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = workspaces.New(store).SetMember(ctx, ws.ID, users["viewer"].ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}
	runtime, err := composeVault(ctx, store, repo, authRoutePolicy{store: store, grants: access.NewGrantsRepo(store)}, vaultBootOptions{Home: home, LogDir: t.TempDir(), DisableWatch: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(runtime.Close)
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(418) })
	return &composedVaultFixture{runtime: runtime, store: store, handler: dispatchVault(next, runtime), home: home, root: t.TempDir(), base: "/api/v1/workspaces/" + ws.ID + "/vault/vaults", tokens: tokens}
}
func (f *composedVaultFixture) request(t *testing.T, user, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	return call(t, f.handler, method, path, body, f.tokens[user], nil)
}
func TestDaemonVaultConcreteRoundtripAndExactRouteDispatch(t *testing.T) {
	t.Parallel()
	f := newComposedVaultFixture(t)
	out := f.request(t, "root", "POST", f.base, fmt.Sprintf(`{"name":"Private","root_path":%q}`, f.root))
	status(t, out, 200)
	var registered vault.VaultRec
	if err := json.Unmarshal(out.Body.Bytes(), &registered); err != nil {
		t.Fatal(err)
	}
	base := fmt.Sprintf("%s/%d", f.base, registered.ID)
	actor, err := auth.New(f.store).Authenticate(context.Background(), f.tokens["root"])
	if err != nil {
		t.Fatal(err)
	}
	other, err := workspaces.New(f.store).Create(context.Background(), "Independent private workspace", t.TempDir(), actor.EffectiveUser.ID)
	if err != nil {
		t.Fatal(err)
	}
	otherBase := fmt.Sprintf("/api/v1/workspaces/%s/vault/vaults/%d", other.ID, registered.ID)
	status(t, f.request(t, "root", "GET", otherBase+"/status", ""), 200)
	status(t, f.request(t, "viewer", "GET", otherBase+"/status", ""), 403)

	for _, text := range []string{"# Before private-searchterm", "# After private-searchterm"} {
		out = f.request(t, "editor", "PUT", base+"/note", fmt.Sprintf(`{"path":"a.md","content":%q}`, text))
		status(t, out, 200)
	}
	out = f.request(t, "viewer", "POST", base+"/search", `{"q":"private-searchterm"}`)
	status(t, out, 200)
	if !strings.Contains(out.Body.String(), "a.md") {
		t.Fatal(out.Body.String())
	}
	out = f.request(t, "viewer", "GET", base+"/graph", "")
	status(t, out, 200)
	out = f.request(t, "viewer", "PUT", base+"/note", `{"path":"a.md","content":"denied"}`)
	status(t, out, 403)
	out = f.request(t, "viewer", "GET", base+"/history?path=a.md", "")
	status(t, out, 200)
	var revisions []vault.VaultRevision
	if err := json.Unmarshal(out.Body.Bytes(), &revisions); err != nil || len(revisions) != 2 {
		t.Fatal(revisions, err)
	}
	hash := sha256.Sum256([]byte("# After private-searchterm"))
	currentHash := hex.EncodeToString(hash[:])
	id := ""
	for _, v := range revisions {
		if v.AfterHash == currentHash {
			id = v.ID
		}
	}
	if id == "" {
		t.Fatal("missing actual revision")
	}
	restore := base + "/history/" + id + "/restore"
	body := fmt.Sprintf(`{"version":"before","if_hash":%q}`, currentHash)
	status(t, f.request(t, "viewer", "POST", restore, body), 403)
	status(t, f.request(t, "editor", "POST", restore, body), 204)
	raw, err := os.ReadFile(filepath.Join(f.root, "a.md"))
	if err != nil || string(raw) != "# Before private-searchterm" {
		t.Fatal(string(raw), err)
	}
	out = f.request(t, "viewer", "HEAD", base+"/note?path=a.md", "")
	status(t, out, 200)
	if out.Body.Len() != 0 || out.Header().Get("Content-Length") == "" {
		t.Fatal(out.Header(), out.Body.String())
	}
	out = f.request(t, "root", "GET", base, "")
	status(t, out, 405)
	if out.Header().Get("Allow") != "PATCH,DELETE" {
		t.Fatal(out.Header())
	}
	status(t, f.request(t, "root", "GET", f.base+"/", ""), 418)
	status(t, f.request(t, "root", "GET", base+"/not-a-source-route", ""), 418)
	status(t, f.request(t, "root", "GET", "/unrelated", ""), 418)
	status(t, f.request(t, "root", "DELETE", base, ""), 204)
	if _, err = os.Stat(filepath.Join(f.root, "a.md")); err != nil {
		t.Fatal("unregister removed source", err)
	}
	// Captured Home, actual DB profile and log roots must all reach the real policy.
	for _, root := range []string{f.home, filepath.Dir(f.storePath(t))} {
		status(t, f.request(t, "editor", "POST", f.base, fmt.Sprintf(`{"name":"refused","root_path":%q}`, root)), 403)
	}
	out = f.request(t, "editor", "POST", f.base, `{"name":"Private Default"}`)
	status(t, out, 200)
	var defaultVault vault.VaultRec
	if err = json.Unmarshal(out.Body.Bytes(), &defaultVault); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(defaultVault.RootPath, filepath.Join(f.home, ".otto", "vault")+string(os.PathSeparator)) {
		t.Fatal("default registration ignored captured private HOME", defaultVault.RootPath)
	}

}
func (f *composedVaultFixture) storePath(t *testing.T) string {
	t.Helper()
	dir, err := ownedStateDirectory(context.Background(), f.store)
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "otto.db")
}

type vaultBlockedBody struct {
	entered, closed chan struct{}
	start, stop     sync.Once
}

func (b *vaultBlockedBody) Read([]byte) (int, error) {
	b.start.Do(func() { close(b.entered) })
	<-b.closed
	return 0, io.ErrClosedPipe
}
func (b *vaultBlockedBody) Close() error { b.stop.Do(func() { close(b.closed) }); return nil }
func TestDaemonVaultCloseJoinsPreEngineBodyAndPreservesBorrowedStore(t *testing.T) {
	t.Parallel()
	f := newComposedVaultFixture(t)
	body := &vaultBlockedBody{entered: make(chan struct{}), closed: make(chan struct{})}
	request := httptest.NewRequest("POST", f.base, nil)
	request.Body = body
	request.Header.Set("Authorization", "Bearer "+f.tokens["root"])
	request.Header.Set("Content-Type", "application/json")
	handled := make(chan struct{})
	go func() { f.handler.ServeHTTP(httptest.NewRecorder(), request); close(handled) }()
	select {
	case <-body.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("handler never entered actual JSON body extraction")
	}
	closed := make(chan struct{})
	go func() { f.runtime.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		_ = body.Close()
		t.Fatal("Close failed to cancel and join admitted pre-engine request")
	}
	select {
	case <-handled:
	default:
		t.Fatal("Close returned while admitted HTTP handler survived")
	}
	if _, err := f.store.Reader.ExecContext(context.Background(), "SELECT 1"); err != nil {
		t.Fatal("Vault closed borrowed state", err)
	}
	status(t, f.request(t, "root", "GET", f.base, ""), 503)
	unaccepted := &vaultBlockedBody{entered: make(chan struct{}), closed: make(chan struct{})}
	rejected := httptest.NewRequest("POST", f.base, nil)
	rejected.Body = unaccepted
	out := httptest.NewRecorder()
	f.handler.ServeHTTP(out, rejected)
	if out.Code != 503 {
		t.Fatal(out.Code)
	}
	select {
	case <-unaccepted.closed:
		t.Fatal("rejected request body was closed without admission")
	default:
	}
	select {
	case <-unaccepted.entered:
		t.Fatal("rejected request body was read without admission")
	default:
	}

	f.runtime.Close()
}

func TestDaemonVaultCloseCancelsAuthenticationBeforeEngineAdmission(t *testing.T) {
	t.Parallel()
	f := newComposedVaultFixture(t)
	// Exhaust the actual SQLite reader pool before authentication, rather than
	// substituting a mock auth callback. Cancellation must release the request.
	f.store.Reader.SetMaxOpenConns(1)
	conn, err := f.store.Reader.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	before := f.store.Reader.Stats().WaitCount
	handled := make(chan struct{})
	go func() { f.request(t, "root", "GET", f.base, ""); close(handled) }()
	deadline := time.Now().Add(3 * time.Second)
	for f.store.Reader.Stats().WaitCount == before {
		if time.Now().After(deadline) {
			t.Fatal("authentication did not block on actual reader pool")
		}
		time.Sleep(time.Millisecond)
	}
	closed := make(chan struct{})
	go func() { f.runtime.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		_ = conn.Close()
		t.Fatal("Close failed to cancel actual pre-engine authentication")
	}
	select {
	case <-handled:
	default:
		t.Fatal("authentication handler survived Close")
	}
	if err = conn.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err = f.store.Reader.ExecContext(context.Background(), "SELECT 1"); err != nil {
		t.Fatal("borrowed store closed", err)
	}
}
