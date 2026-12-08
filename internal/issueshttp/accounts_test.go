package issueshttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/identity"
	"otto/internal/issues"
	"otto/internal/secrets"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"testing"
)

type accountHTTPFixture struct {
	h                *Handler
	repo             *issues.Repository
	sec              secrets.SecretStore
	secDir           string
	alice, bob, root identity.User
	actor            identity.User
}

func setupAccounts(t *testing.T) *accountHTTPFixture {
	t.Helper()
	ctx := context.Background()
	s, e := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	secDir := t.TempDir()
	f := &accountHTTPFixture{repo: issues.NewRepository(s), sec: secrets.NewFileStore(secDir), secDir: secDir}
	for _, p := range []struct {
		name string
		root bool
		dst  *identity.User
	}{{"alice", false, &f.alice}, {"bob", false, &f.bob}, {"root", true, &f.root}} {
		*p.dst, e = identity.New(s).Create(ctx, p.name, "x", p.name, p.root)
		if e != nil {
			t.Fatal(e)
		}
		if e = access.NewGrantsRepo(s).SetGrants(ctx, p.dst.ID, []access.Grant{{Feature: access.Issues, Capability: access.Edit}}); e != nil {
			t.Fatal(e)
		}
	}
	f.actor = f.alice
	f.h, e = New(Options{Store: s, Repo: f.repo, Secrets: f.sec, Resolve: func(*http.Request) (auth.Context, error) {
		return auth.Context{RealUser: f.actor, EffectiveUser: f.actor}, nil
	}, Guard: func(*http.Request, auth.Context, string) error { return nil }})
	if e != nil {
		t.Fatal(e)
	}
	return f
}
func (f *accountHTTPFixture) call(method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}
func (f *accountHTTPFixture) create(t *testing.T, body string) map[string]any {
	t.Helper()
	w := f.call("POST", "/issue/accounts", body)
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	var m map[string]any
	if e := json.Unmarshal(w.Body.Bytes(), &m); e != nil {
		t.Fatal(e)
	}
	return m
}

const jiraAccount = `{"provider":"jira","label":"work","email":"a@example.com","base_url":"https://acme.atlassian.net","token":"old-token","token_expires_at":"2027-01-01T00:00:00Z"}`

func TestSourceHTTPCreateValidatesAndNeverEchoesToken(t *testing.T) {
	f := setupAccounts(t)
	for _, field := range []string{"token", "email", "base_url"} {
		var m map[string]any
		json.Unmarshal([]byte(jiraAccount), &m)
		m[field] = " "
		raw, _ := json.Marshal(m)
		if w := f.call("POST", "/issue/accounts", string(raw)); w.Code != 400 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if _, e := os.Stat(filepath.Join(f.secDir, secrets.PlaintextFile)); !os.IsNotExist(e) {
		t.Fatalf("refused create stored a secret: %v", e)
	}
	rows, e := f.repo.ListAllAccounts(context.Background())
	if e != nil || len(rows) != 0 {
		t.Fatal(rows, e)
	}
	m := f.create(t, `{"provider":"linear","label":"l","email":"","base_url":"","token":"lin_api_secret"}`)
	if m["provider"] != "linear" || m["email"] != "" || m["base_url"] != "https://linear.app" {
		t.Fatal(m)
	}
	row, e := f.repo.GetAccount(context.Background(), m["id"].(string))
	if e != nil || !strings.HasPrefix(row.TokenRef, "issueacct-") {
		t.Fatal(row, e)
	}
	value, ok, e := f.sec.Get(row.TokenRef)
	if e != nil || !ok || value != "lin_api_secret" {
		t.Fatal(ok, e)
	}
	raw, _ := json.Marshal(m)
	if strings.Contains(string(raw), "lin_api_secret") || strings.Contains(string(raw), "token_ref") {
		t.Fatal(string(raw))
	}
	if w := f.call("POST", "/issue/accounts", `{"provider":"linear","label":"l","email":"","base_url":"","token":""}`); w.Code != 400 {
		t.Fatal(w.Code)
	}
}
func TestSourceHTTPAccountHostRotationAndExpiry(t *testing.T) {
	f := setupAccounts(t)
	m := f.create(t, jiraAccount)
	id := m["id"].(string)
	old, _ := f.repo.GetAccount(context.Background(), id)
	path := "/issue/accounts/" + id
	if w := f.call("PATCH", path, `{"base_url":"https://evil.example"}`); w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
	if v, ok, _ := f.sec.Get(old.TokenRef); !ok || v != "old-token" {
		t.Fatal(ok)
	}
	w := f.call("PATCH", path, `{"base_url":"https://ACME.atlassian.net/wiki","label":"renamed"}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var got map[string]any
	json.Unmarshal(w.Body.Bytes(), &got)
	if got["label"] != "renamed" || got["email"] != "a@example.com" || !strings.HasPrefix(got["token_expires_at"].(string), "2027-01-01") {
		t.Fatal(got)
	}
	current, _ := f.repo.GetAccount(context.Background(), id)
	if current.TokenRef != old.TokenRef {
		t.Fatal(current)
	}
	w = f.call("PATCH", path, `{"base_url":"https://other.atlassian.net","token":"new-token","token_expires_at":null}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	current, _ = f.repo.GetAccount(context.Background(), id)
	if current.TokenRef == old.TokenRef || current.TokenExpiresAt != nil {
		t.Fatal(current)
	}
	if _, ok, _ := f.sec.Get(old.TokenRef); ok {
		t.Fatal("old secret remains")
	}
	if v, ok, _ := f.sec.Get(current.TokenRef); !ok || v != "new-token" {
		t.Fatal(ok)
	}
}
func TestSourceHTTPAccountsOwnershipListDelete(t *testing.T) {
	f := setupAccounts(t)
	m := f.create(t, jiraAccount)
	id := m["id"].(string)
	row, _ := f.repo.GetAccount(context.Background(), id)
	f.actor = f.bob
	if w := f.call("PATCH", "/issue/accounts/"+id, `{"label":"stolen"}`); w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := f.call("DELETE", "/issue/accounts/"+id, ""); w.Code != 403 {
		t.Fatal(w.Code)
	}
	if w := f.call("GET", "/issue/accounts", ""); w.Code != 200 || w.Body.String() != "[]" {
		t.Fatal(w.Code, w.Body.String())
	}
	f.actor = f.root
	if w := f.call("GET", "/issue/accounts", ""); w.Body.String() != "[]" {
		t.Fatal(w.Body.String())
	}
	if w := f.call("PATCH", "/issue/accounts/"+id, `{"label":"root"}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	f.actor = f.alice
	if w := f.call("HEAD", "/issue/accounts", ""); w.Code != 200 || w.Body.Len() != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := f.call("DELETE", "/issue/accounts/"+id, ""); w.Code != 204 {
		t.Fatal(w.Code)
	}
	if _, ok, _ := f.sec.Get(row.TokenRef); ok {
		t.Fatal("secret not deleted")
	}
	if w := f.call("GET", "/issue/accounts", ""); w.Body.String() != "[]" {
		t.Fatal(w.Body.String())
	}
	if w := f.call("PATCH", "/issue/accounts/"+id, `{}`); w.Code != 404 {
		t.Fatal(w.Code)
	}
	if w := f.call("PUT", "/issue/accounts", `{}`); w.Code != 405 {
		t.Fatal(w.Code)
	}
}

func TestSourceHTTPListingsOnlyCallersOwnAccounts(t *testing.T) {
	f := setupAccounts(t)
	f.create(t, jiraAccount)
	f.actor = f.bob
	f.create(t, `{"provider":"linear","label":"l","email":"","base_url":"","token":"bob-token"}`)
	for _, c := range []struct {
		user     identity.User
		provider string
	}{{f.alice, "jira"}, {f.bob, "linear"}} {
		f.actor = c.user
		w := f.call("GET", "/issue/accounts", "")
		var rows []map[string]any
		if e := json.Unmarshal(w.Body.Bytes(), &rows); e != nil || len(rows) != 1 || rows[0]["provider"] != c.provider {
			t.Fatal(w.Code, w.Body.String(), e)
		}
	}
}
