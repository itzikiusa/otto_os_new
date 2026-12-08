package accesshttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"otto/internal/access"
	"otto/internal/identity"
)

func TestSourceDelegationSixCases(t *testing.T) {
	u := identity.User{ID: "admin"}
	rule := func(id, subject string, ops ...string) access.AccessRule {
		return access.AccessRule{ID: id, SubjectKind: access.SubjectUser, SubjectID: subject, Effect: access.Allow, Operations: ops, GrantableOperations: []string{}}
	}
	base := func() access.AccessPolicy {
		a := rule("delegation", "admin", "discover", "manage_access")
		a.GrantableOperations = []string{"discover", "db_query"}
		return access.AccessPolicy{Kind: access.Connection, ResourceID: "connection", Mode: access.Enforced, Revision: 1, Rules: []access.AccessRule{a}}
	}
	for _, tc := range []struct {
		name    string
		prepare func(*access.AccessPolicy, *access.AccessPolicy)
		groups  []string
		allowed bool
	}{
		{"schema ceiling", func(o, n *access.AccessPolicy) { n.Rules = append(n.Rules, rule("schema", "bob", "db_schema")) }, nil, false},
		{"self group", func(o, n *access.AccessPolicy) {
			r := rule("query", "admins", "db_query")
			r.SubjectKind = access.SubjectGroup
			n.Rules = append(n.Rules, r)
		}, []string{"admins"}, false},
		{"other query", func(o, n *access.AccessPolicy) { n.Rules = append(n.Rules, rule("query", "bob", "db_query")) }, nil, true},
		{"deny removal", func(o, n *access.AccessPolicy) {
			r := rule("restriction", "bob", "db_query")
			r.Effect = access.Deny
			o.Rules = append(o.Rules, r)
		}, nil, false},
		{"child scoped", func(o, n *access.AccessPolicy) {
			children := []string{"development"}
			o.Rules[0].Children = &children
			n.Rules[0].Children = &children
			n.Rules = append(n.Rules, rule("query", "bob", "db_query"))
		}, nil, false},
		{"disable enforcement", func(o, n *access.AccessPolicy) { n.Mode = access.Legacy }, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			old, next := base(), base()
			tc.prepare(&old, &next)
			e := validateDelegation(u, tc.groups, old, next)
			if (e == nil) != tc.allowed {
				t.Fatal(e)
			}
		})
	}
}
func rawCall(f *fixture, method, path, body, user string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if user != "" {
		r.Header.Set("Authorization", "Bearer "+f.token[user])
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}
func TestPolicyManagementPreviewCASAndEffectivePrivacy(t *testing.T) {
	f := setup(t)
	p, e := access.NewResourceAccessRepo(f.s).GetPolicy(context.Background(), access.Connection, f.connection)
	if e != nil {
		t.Fatal(e)
	}
	w := f.call("GET", "", "", "alice")
	if w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	p.Mode = access.Enforced
	body, _ := json.Marshal(map[string]any{"policy": p})
	w = f.call("PUT", "", string(body), "root")
	if w.Code != 409 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.call("POST", "/preview", string(body), "root")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var preview AccessPreview
	if e = json.Unmarshal(w.Body.Bytes(), &preview); e != nil {
		t.Fatal(e)
	}
	if len(preview.Token) != 64 || len(preview.Changes) != 2 {
		t.Fatal(preview)
	}
	body, _ = json.Marshal(map[string]any{"policy": p, "preview_token": preview.Token})
	w = f.call("PUT", "", string(body), "root")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.call("PUT", "", string(body), "root")
	if w.Code != 409 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.call("GET", "/effective?user_id="+f.alice.ID, "", "root")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var effective EffectiveAccess
	_ = json.Unmarshal(w.Body.Bytes(), &effective)
	if effective.UserID != f.alice.ID || effective.Operations["discover"].Allowed {
		t.Fatal(effective)
	}
	w = f.call("GET", "/subjects", "", "root")
	if w.Code != 200 || strings.Contains(w.Body.String(), "password") {
		t.Fatal(w.Code, w.Body.String())
	}
	f.connection = "missing"
	if missing := f.call("GET", "", "", "root"); missing.Code != 404 {
		t.Fatal("root management must resolve actual resource", missing.Code, missing.Body.String())
	}
}
func TestRootGroupsRolesAndMembers(t *testing.T) {
	f := setup(t)
	call := func(method, path, body string) *httptest.ResponseRecorder {
		return rawCall(f, method, "/api/v1/access"+path, body, "root")
	}
	w := call("POST", "/groups", `{"name":"Private","description":null}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var g access.AccessGroup
	_ = json.Unmarshal(w.Body.Bytes(), &g)
	for _, tc := range []struct {
		method, path, body string
		status             int
	}{{"GET", "/groups", "", 200}, {"PUT", "/groups/" + g.ID, `{"name":"Updated"}`, 200}, {"PUT", "/groups/" + g.ID + "/members/" + f.alice.ID, `{}`, 204}, {"GET", "/groups/" + g.ID + "/members", "", 200}, {"DELETE", "/groups/" + g.ID + "/members/" + f.alice.ID, "", 204}, {"DELETE", "/groups/" + g.ID, "", 204}} {
		w = call(tc.method, tc.path, tc.body)
		if w.Code != tc.status {
			t.Fatal(tc, w.Code, w.Body.String())
		}
	}
	w = call("POST", "/roles", `{"name":"Query","kind":"connection","operations":["db_query"]}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var role access.AccessRole
	_ = json.Unmarshal(w.Body.Bytes(), &role)
	if len(role.GrantableOperations) != 0 {
		t.Fatal(role)
	}
	for _, tc := range []struct {
		method, path, body string
		status             int
	}{{"GET", "/roles", "", 200}, {"PUT", "/roles/" + role.ID, `{"name":"Browse","kind":"connection","operations":["db_browse"],"grantable_operations":[]}`, 200}, {"DELETE", "/roles/" + role.ID, "", 204}} {
		w = call(tc.method, tc.path, tc.body)
		if w.Code != tc.status {
			t.Fatal(tc, w.Code, w.Body.String())
		}
	}
	if w = rawCall(f, "POST", "/api/v1/access/groups", `{"name":"escalate"}`, "alice"); w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = call(http.MethodHead, "/groups", ""); w.Code != 200 || w.Body.Len() != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
}
