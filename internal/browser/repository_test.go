package browser

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/core"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"testing"
)

func browserStore(t *testing.T) *state.Store {
	t.Helper()
	s, e := state.Open(context.Background(), filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	return s
}
func TestSourceTabCRUDRoundtrip(t *testing.T) {
	s := browserStore(t)
	r, e := NewTabsRepo(s)
	if e != nil {
		t.Fatal(e)
	}
	ctx := context.Background()
	tab, e := r.Create(ctx, NewTab{WorkspaceID: "ws1", URL: "https://example.com"})
	if e != nil {
		t.Fatal(e)
	}
	if e = r.UpdateNav(ctx, tab.ID, "https://example.com/a", "Example A"); e != nil {
		t.Fatal(e)
	}
	listed, e := r.List(ctx, "ws1")
	if e != nil {
		t.Fatal(e)
	}
	if len(listed) != 1 {
		t.Fatal(len(listed))
	}
	if listed[0].Title != "Example A" {
		t.Fatal(listed[0].Title)
	}
	got, ok, e := r.Get(ctx, tab.ID)
	if e != nil || !ok {
		t.Fatal(ok, e)
	}
	if got.WorkspaceID != "ws1" {
		t.Fatal(got.WorkspaceID)
	}
	if got.Title != "Example A" {
		t.Fatal(got.Title)
	}
	if e = r.Delete(ctx, tab.ID); e != nil {
		t.Fatal(e)
	}
	listed, e = r.List(ctx, "ws1")
	if e != nil || len(listed) != 0 {
		t.Fatal(listed, e)
	}
	_, ok, e = r.Get(ctx, tab.ID)
	if e != nil || ok {
		t.Fatal(ok, e)
	}
}
func TestSourceAnnotationsKeyOnURLSurviveTabDelete(t *testing.T) {
	s := browserStore(t)
	tabs, _ := NewTabsRepo(s)
	anns, _ := NewAnnotationsRepo(s)
	ctx := context.Background()
	tab, e := tabs.Create(ctx, NewTab{WorkspaceID: "ws1", URL: "https://a.io"})
	if e != nil {
		t.Fatal(e)
	}
	_, e = anns.Create(ctx, NewAnnotation{WorkspaceID: "ws1", TabID: &tab.ID, URL: "https://a.io", Selector: "#hero > h1", Excerpt: "<h1>Hi</h1>", Text: "Hi", Comment: "check this", Color: "yellow"})
	if e != nil {
		t.Fatal(e)
	}
	if e = tabs.Delete(ctx, tab.ID); e != nil {
		t.Fatal(e)
	}
	perURL, e := anns.ListForURL(ctx, "ws1", "https://a.io")
	if e != nil {
		t.Fatal(e)
	}
	if len(perURL) != 1 {
		t.Fatal("annotation must survive tab close")
	}
}
func newCredential(ws, domain, user, ref string) NewCredential {
	return NewCredential{ID: core.NewID(), WorkspaceID: ws, Domain: domain, Username: user, KeychainRef: ref}
}
func TestSourceCredentialCRUDNeverSerializesSecret(t *testing.T) {
	s := browserStore(t)
	r, _ := NewCredentialsRepo(s)
	ctx := context.Background()
	v, e := r.Create(ctx, newCredential("ws1", "example.com", "alice", "browser-cred-1"))
	if e != nil {
		t.Fatal(e)
	}
	if v.AllowAgentUse {
		t.Fatal("allow_agent_use must default false")
	}
	raw, _ := json.Marshal(v)
	if strings.Contains(strings.ToLower(string(raw)), "password") {
		t.Fatal("password key leaked")
	}
	listed, e := r.List(ctx, "ws1")
	if e != nil {
		t.Fatal(e)
	}
	if len(listed) != 1 {
		t.Fatal(len(listed))
	}
	if listed[0].Domain != "example.com" {
		t.Fatal(listed[0].Domain)
	}
	notes, enabled := "rotated quarterly", true
	v, e = r.Update(ctx, v.ID, CredentialPatch{Notes: &notes, AllowAgentUse: &enabled})
	if e != nil {
		t.Fatal(e)
	}
	if v.Notes != "rotated quarterly" {
		t.Fatal(v.Notes)
	}
	if !v.AllowAgentUse {
		t.Fatal("agent opt-in lost")
	}
	if e = r.TouchLastUsed(ctx, v.ID); e != nil {
		t.Fatal(e)
	}
	got, ok, e := r.Get(ctx, v.ID)
	if e != nil || !ok {
		t.Fatal(ok, e)
	}
	if got.LastUsedAt == nil {
		t.Fatal("last_used_at missing")
	}
	if e = r.Delete(ctx, v.ID); e != nil {
		t.Fatal(e)
	}
	_, ok, e = r.Get(ctx, v.ID)
	if e != nil || ok {
		t.Fatal(ok, e)
	}
	listed, e = r.List(ctx, "ws1")
	if e != nil || len(listed) != 0 {
		t.Fatal(listed, e)
	}
}
func TestSourceCredentialUniqueWorkspaceDomainUsername(t *testing.T) {
	s := browserStore(t)
	r, _ := NewCredentialsRepo(s)
	ctx := context.Background()
	_, e := r.Create(ctx, newCredential("ws1", "example.com", "alice", "browser-cred-1"))
	if e != nil {
		t.Fatal(e)
	}
	_, e = r.Create(ctx, newCredential("ws1", "example.com", "alice", "browser-cred-2"))
	var domain core.Error
	if !errors.As(e, &domain) || domain.Kind != core.Conflict {
		t.Fatal("duplicate must Conflict", e)
	}
	for _, v := range []NewCredential{newCredential("ws2", "example.com", "alice", "browser-cred-3"), newCredential("ws1", "example.com", "bob", "browser-cred-4")} {
		if _, e = r.Create(ctx, v); e != nil {
			t.Fatal(e)
		}
	}
}
func TestSourceDomainExact(t *testing.T) {
	if !MatchDomain("example.com", "example.com") {
		t.Fatal("exact")
	}
	if !MatchDomain("Example.COM", "example.com") {
		t.Fatal("ASCII case")
	}
}
func TestSourceDomainSubdomain(t *testing.T) {
	if !MatchDomain("login.example.com", "example.com") {
		t.Fatal("subdomain")
	}
	if !MatchDomain("a.b.example.com", "example.com") {
		t.Fatal("nested subdomain")
	}
}
func TestSourceDomainRejectsUnrelatedAndReverse(t *testing.T) {
	if MatchDomain("evilexample.com", "example.com") {
		t.Fatal("suffix")
	}
	if MatchDomain("example.com", "login.example.com") {
		t.Fatal("reverse")
	}
	if MatchDomain("notexample.com", "example.com") {
		t.Fatal("unrelated")
	}
}
func TestRepositorySourceDefaultsRawStringsNullableBoolAndBorrowedStore(t *testing.T) {
	s := browserStore(t)
	ctx := context.Background()
	tabs, _ := NewTabsRepo(s)
	anns, _ := NewAnnotationsRepo(s)
	creds, _ := NewCredentialsRepo(s)
	tab, e := tabs.Create(ctx, NewTab{WorkspaceID: "raw", URL: "about:blank"})
	if e != nil || tab.Mode != "reader" || tab.Title != "" || len(tab.ID) != 26 || !strings.HasSuffix(tab.CreatedAt, "+00:00") {
		t.Fatal(tab, e)
	}
	if e = tabs.SetMode(ctx, tab.ID, "live"); e != nil {
		t.Fatal(e)
	}
	got, ok, e := tabs.Get(ctx, tab.ID)
	if e != nil || !ok || got.Mode != "live" {
		t.Fatal(got, ok, e)
	}
	ann, e := anns.Create(ctx, NewAnnotation{WorkspaceID: "raw", URL: "u", Selector: "s", Color: ""})
	if e != nil {
		t.Fatal(e)
	}
	raw, _ := json.Marshal(ann)
	if !strings.Contains(string(raw), `"tab_id":null`) {
		t.Fatal(string(raw))
	}
	if e = anns.UpdateComment(ctx, ann.ID, "new"); e != nil {
		t.Fatal(e)
	}
	a, _, e := anns.Get(ctx, ann.ID)
	if e != nil || a.Comment != "new" {
		t.Fatal(a, e)
	}
	v, e := creds.Create(ctx, newCredential("raw", "D", "U", "opaque"))
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.Writer.Exec(`UPDATE browser_credentials SET created_at='not-a-date',last_used_at='arbitrary',allow_agent_use=7 WHERE id=?`, v.ID); e != nil {
		t.Fatal(e)
	}
	v, ok, e = creds.Get(ctx, v.ID)
	if e != nil || !ok || v.CreatedAt != "not-a-date" || v.LastUsedAt == nil || *v.LastUsedAt != "arbitrary" || !v.AllowAgentUse {
		t.Fatal(v, e)
	}
	if _, e = s.Writer.Exec(`UPDATE browser_tabs SET created_at='raw stamp' WHERE id=?`, tab.ID); e != nil {
		t.Fatal(e)
	}
	got, _, e = tabs.Get(ctx, tab.ID)
	if e != nil || got.CreatedAt != "raw stamp" {
		t.Fatal(got, e)
	}
	if e = anns.Delete(ctx, ann.ID); e != nil {
		t.Fatal(e)
	}
	list, e := anns.List(ctx, "raw")
	if e != nil || len(list) != 0 {
		t.Fatal(list, e)
	}
	for _, e := range []error{tabs.UpdateNav(ctx, "missing", "u", "t"), tabs.SetMode(ctx, "missing", "mode"), tabs.Delete(ctx, "missing"), anns.UpdateComment(ctx, "missing", "c"), anns.Delete(ctx, "missing"), creds.TouchLastUsed(ctx, "missing"), creds.Delete(ctx, "missing")} {
		if e != nil {
			t.Fatal("missing mutation should no-op", e)
		}
	}
	if _, e = creds.Update(ctx, "missing", CredentialPatch{}); e == nil {
		t.Fatal("missing credential update")
	}
	if e = s.Reader.PingContext(ctx); e != nil {
		t.Fatal("borrowed store closed", e)
	}
}
