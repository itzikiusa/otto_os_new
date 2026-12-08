package githttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/gitcmd"
	"otto/internal/gitservice"
	"otto/internal/identity"
	"otto/internal/secrets"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
)

type fixture struct {
	handler      *Handler
	store        *gitservice.Store
	workspace    string
	root         string
	owner, other identity.User
	secret       *secrets.FileStore
}

func fixtureHTTP(t *testing.T, configure ...func(*Options)) *fixture {
	t.Helper()
	ctx := context.Background()
	database, err := featureTemplate.Clone(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	users := identity.New(database)
	owner, err := users.Create(ctx, "owner", "unused", "Owner", false)
	if err != nil {
		t.Fatal(err)
	}
	other, err := users.Create(ctx, "other", "unused", "Other", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, user := range []identity.User{owner, other} {
		if err := access.NewGrantsRepo(database).SetGrants(ctx, user.ID, []access.Grant{{Feature: access.Git, Capability: access.Edit}}); err != nil {
			t.Fatal(err)
		}
	}
	root := t.TempDir()
	cmd := gitcmd.HardenedStdCommand("init", "-b", "main")
	gitcmd.TestHermetic(cmd)
	cmd.Dir = root
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("init %v %s", err, output)
	}
	for _, args := range [][]string{{"config", "user.name", "Fixture"}, {"config", "user.email", "fixture@example.invalid"}} {
		cmd := gitcmd.HardenedStdCommand(args...)
		gitcmd.TestHermetic(cmd)
		cmd.Dir = root
		if err := cmd.Run(); err != nil {
			t.Fatal(err)
		}
	}
	wsrepo := workspaces.New(database)
	workspace, err := wsrepo.Create(ctx, "Fixture", root, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	secret := secrets.NewFileStore(t.TempDir())
	store := gitservice.NewStore(database)
	policy := NewPolicy(database, func(*http.Request, auth.Context, string) error { return nil })
	bus, err := events.NewBus(16)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(bus.Close)
	options := Options{Events: bus, Store: store, Workspaces: wsrepo, Secrets: secret, Policy: policy, Resolve: func(r *http.Request) (auth.Context, error) {
		user := owner
		if r.Header.Get("X-Fixture-User") == "other" {
			user = other
		}
		return auth.Context{RealUser: user, EffectiveUser: user}, nil
	}, LocalOptions: gitservice.Options{Environment: []string{"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1"}}}
	for _, configure := range configure {
		configure(&options)
	}
	handler, err := New(options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(handler.Close)
	return &fixture{handler, store, workspace.ID, root, owner, other, secret}
}
func request(t *testing.T, f *fixture, method, path, body, user string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if user != "" {
		r.Header.Set("X-Fixture-User", user)
	}
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, r)
	return w
}
func decodeRepo(t *testing.T, response *httptest.ResponseRecorder) gitservice.Repo {
	t.Helper()
	if response.Code != 200 {
		t.Fatalf("repo response=%d %s", response.Code, response.Body.String())
	}
	var result gitservice.Repo
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}
func register(t *testing.T, f *fixture) gitservice.Repo {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"path": f.root})
	return decodeRepo(t, request(t, f, "POST", "/api/v1/workspaces/"+f.workspace+"/repos", string(body), ""))
}
func TestRealHTTPRegisterStageCommitStatusAndUnregisterKeepFiles(t *testing.T) {
	t.Parallel()
	f := fixtureHTTP(t)
	repo := register(t, f)
	again := register(t, f)
	if repo.ID != again.ID {
		t.Fatal("register minted duplicate")
	}
	if err := os.WriteFile(filepath.Join(f.root, "file"), []byte("work\n"), 0600); err != nil {
		t.Fatal(err)
	}
	status := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/status", "", "")
	if status.Code != 200 || status.Header().Get("x-otto-status-cache") != "miss" {
		t.Fatalf("status=%d %s", status.Code, status.Body.String())
	}
	cached := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/status", "", "")
	if cached.Header().Get("x-otto-status-cache") != "hit" {
		t.Fatal("missing cache hit")
	}
	for _, step := range []struct{ action, body string }{{"stage", `{"paths":["file"]}`}, {"commit", `{"message":"HTTP fixture","sign":false}`}} {
		w := request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/"+step.action, step.body, "")
		if w.Code != 200 {
			t.Fatalf("%s=%d %s", step.action, w.Code, w.Body.String())
		}
	}
	log := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/log?limit=0", "", "")
	if log.Code != 200 || !strings.Contains(log.Body.String(), "HTTP fixture") {
		t.Fatalf("log=%d %s", log.Code, log.Body.String())
	}
	removed := request(t, f, "DELETE", "/api/v1/repos/"+repo.ID, "", "")
	if removed.Code != 204 {
		t.Fatalf("delete=%d %s", removed.Code, removed.Body.String())
	}
	if _, err := os.Stat(filepath.Join(f.root, "file")); err != nil {
		t.Fatal("unregister removed checkout files")
	}
}
func TestWorkspaceAndCredentialOwnershipAndUnknownRoutes(t *testing.T) {
	t.Parallel()
	f := fixtureHTTP(t)
	repo := register(t, f)
	denied := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/status", "", "other")
	if denied.Code != 403 {
		t.Fatalf("foreign workspace=%d", denied.Code)
	}
	created := request(t, f, "POST", "/api/v1/git/accounts", `{"provider":"github","label":"fixture","username":"fixture","token":"private-value"}`, "")
	if created.Code != 200 || strings.Contains(created.Body.String(), "private-value") {
		t.Fatalf("account=%d %s", created.Code, created.Body.String())
	}
	var account gitservice.Account
	if err := json.Unmarshal(created.Body.Bytes(), &account); err != nil {
		t.Fatal(err)
	}
	foreign := request(t, f, "PATCH", "/api/v1/git/accounts/"+account.ID, `{"label":"stolen"}`, "other")
	if foreign.Code != 403 {
		t.Fatalf("foreign account=%d", foreign.Code)
	}
	for _, path := range []string{"/api/v1/repos/" + repo.ID + "/checkout/update", "/api/v1/repos/" + repo.ID + "/status/", "/api/v1/git/accounts/" + account.ID + "/unknown"} {
		if f.handler.Handles(httptest.NewRequest("POST", path, nil)) {
			t.Fatalf("claimed unknown route %s", path)
		}
	}
	bad := request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/stage", `{"paths":[null]}`, "")
	if bad.Code != 422 {
		t.Fatalf("null path accepted=%d %s", bad.Code, bad.Body.String())
	}
}
func TestTokenRotationSwitchesRowBeforeDeletingOldSecret(t *testing.T) {
	t.Parallel()
	f := fixtureHTTP(t)
	created := request(t, f, "POST", "/api/v1/git/accounts", `{"provider":"github","label":"fixture","username":"fixture","token":"old-value"}`, "")
	var account gitservice.Account
	if err := json.Unmarshal(created.Body.Bytes(), &account); err != nil {
		t.Fatal(err)
	}
	update := request(t, f, "PATCH", "/api/v1/git/accounts/"+account.ID, `{"token":"new-value"}`, "")
	if update.Code != 200 {
		t.Fatalf("rotate=%d %s", update.Code, update.Body.String())
	}
	var rotated gitservice.Account
	if err := json.Unmarshal(update.Body.Bytes(), &rotated); err != nil {
		t.Fatal(err)
	}
	if rotated.TokenRef == account.TokenRef {
		t.Fatal("rotation reused ref")
	}
	if value, ok, err := f.secret.Get(rotated.TokenRef); err != nil || !ok || value != "new-value" {
		t.Fatal("new secret missing")
	}
	if _, ok, err := f.secret.Get(account.TokenRef); err != nil || ok {
		t.Fatal("old secret retained after successful switch")
	}
}
