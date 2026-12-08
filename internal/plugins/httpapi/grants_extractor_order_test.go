package httpapi

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"otto/internal/access"
)

// Source routes/grants.rs::put_plugin_grants accepts Path + Json before its
// require_root and target lookup. Global users:admin policy remains outside.
func TestPluginSourceGrantJSONBeforeRootAndTargetLookup(t *testing.T) {
	f := newFixture(t)
	if err := f.grants.SetGrants(context.Background(), f.member, []access.Grant{{Feature: access.Users, Capability: access.Admin}}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, token, target, body string
		want                      int
	}{
		{"nonroot missing field", f.memberToken, f.member, `{}`, 422},
		{"nonroot null array", f.memberToken, f.member, `{"grants":null}`, 422},
		{"nonroot malformed", f.memberToken, f.member, `{`, 400},
		{"nonroot valid reaches root", f.memberToken, f.member, `{"grants":[]}`, 403},
		{"root missing target malformed", f.rootToken, "fixture-does-not-exist", `{`, 400},
		{"root missing target missing field", f.rootToken, "fixture-does-not-exist", `{}`, 422},
		{"root valid reaches missing target", f.rootToken, "fixture-does-not-exist", `{"grants":[]}`, 404},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("PUT", "/api/v1/users/"+tc.target+"/plugin-grants", strings.NewReader(tc.body))
			req.Header.Set("Authorization", "Bearer "+tc.token)
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			f.handler.ServeHTTP(w, req)
			if w.Code != tc.want {
				t.Fatalf("source extraction→root→target precedence: got%d want%d: %s", w.Code, tc.want, w.Body.String())
			}
		})
	}
	grants, err := f.grants.PluginGrantsFor(context.Background(), f.member)
	if err != nil {
		t.Fatal(err)
	}
	if len(grants) != 0 {
		t.Fatal("rejected PUT altered user plugin grants")
	}
}
