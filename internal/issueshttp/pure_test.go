package issueshttp

import (
	"encoding/json"
	"errors"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/issues"
	"strings"
	"testing"
)

func TestSourceHTTPOwnerAuthorized(t *testing.T) {
	if e := auth.AuthorizeOwner(issues.IssueAccount{UserID: "alice"}, identity.User{ID: "alice"}); e != nil {
		t.Fatal(e)
	}
}
func TestSourceHTTPNonOwnerForbidden(t *testing.T) {
	e := auth.AuthorizeOwner(issues.IssueAccount{UserID: "alice"}, identity.User{ID: "mallory"})
	var c core.Error
	if !errors.As(e, &c) || c.Kind != core.Forbidden {
		t.Fatal(e)
	}
}
func TestSourceHTTPRootAnyAccount(t *testing.T) {
	if e := auth.AuthorizeOwner(issues.IssueAccount{UserID: "alice"}, identity.User{ID: "root", IsRoot: true}); e != nil {
		t.Fatal(e)
	}
}
func TestSourceHTTPListingMetaOnlyWhenAsked(t *testing.T) {
	p := map[string]string{}
	if wantsMeta(p) {
		t.Fatal("meta")
	}
	raw, _ := json.Marshal(listing([]int{1, 2}, true, false))
	if string(raw) != "[1,2]" {
		t.Fatal(string(raw))
	}
	p["meta"] = "1"
	if !wantsMeta(p) {
		t.Fatal("no meta")
	}
	raw, _ = json.Marshal(listing([]int{1}, true, true))
	if string(raw) != `{"items":[1],"truncated":true}` {
		t.Fatal(string(raw))
	}
}
func TestSourceHTTPHostNeedsFreshToken(t *testing.T) {
	cur := "https://acme.atlassian.net"
	blank, newToken := "  ", "new"
	for _, c := range []struct {
		next  string
		token *string
		ok    bool
	}{{"https://evil.example", nil, false}, {"https://evil.example", &blank, false}, {"http://acme.atlassian.net", nil, false}, {"https://acme.atlassian.net:8443", nil, false}, {"https://evil.example", &newToken, true}, {"https://ACME.atlassian.net/wiki/", nil, true}, {cur, nil, true}} {
		e := requireTokenForHostChange(cur, c.next, c.token)
		if (e == nil) != c.ok {
			t.Fatal(c, e)
		}
	}
}
func TestHTTPAccountsExtractorsAndConstructor(t *testing.T) {
	if _, e := New(Options{}); e == nil {
		t.Fatal("missing host deps accepted")
	}
	f := setupAccounts(t)
	w := f.call("POST", "/issue/accounts", `{"provider":"linear","label":"l","token":"x"}`)
	if w.Code != 422 || !strings.Contains(w.Body.String(), "email") {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.call("POST", "/issue/accounts", `{"provider":"linear","label":"l","email":"","base_url":"","token":"x","token":"y"}`)
	if w.Code != 422 || !strings.Contains(w.Body.String(), "duplicate field") {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.call("PATCH", "/issue/accounts/missing", `{"label":123}`)
	if w.Code != 422 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.call("POST", "/issue/accounts", `["linear","l","","","x"]`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
}
