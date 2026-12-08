package httpapi

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"otto/internal/access"
)

func TestPluginSourceInstallAndGrantJSONEOFAndMediaBoundaries(t *testing.T) {
	f := newFixture(t)
	if err := f.grants.SetGrants(context.Background(), f.member, []access.Grant{{Feature: access.Settings, Capability: access.Admin}, {Feature: access.Users, Capability: access.Admin}}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, method, path, body, media string
		want                            int
	}{
		{"install EOF", "POST", "/api/v1/plugin-admin/install", "", "application/json", 400},
		{"install trailing object", "POST", "/api/v1/plugin-admin/install", `{"source":"unused"}{}`, "application/json", 400},
		{"install trailing garbage", "POST", "/api/v1/plugin-admin/install", `{"source":"unused"}x`, "application/json", 400},
		{"install whitespace accepted", "POST", "/api/v1/plugin-admin/install", "{\"source\":\"unused\"} \n\t", "application/json; charset=utf-8", 403},
		{"install suffix media accepted", "POST", "/api/v1/plugin-admin/install", `{"source":"unused"}`, "application/problem+json", 403},
		{"grant EOF", "PUT", "/api/v1/users/" + f.member + "/plugin-grants", "", "application/json", 400},
		{"grant trailing object", "PUT", "/api/v1/users/" + f.member + "/plugin-grants", `{"grants":[]}{}`, "application/json", 400},
		{"grant wrong media", "PUT", "/api/v1/users/" + f.member + "/plugin-grants", `{"grants":[]}`, "text/plain", 415},
		{"grant nested positional", "PUT", "/api/v1/users/" + f.member + "/plugin-grants", `[[["unused","view"]]]`, "application/json", 403},
		{"grant unknown fields ignored", "PUT", "/api/v1/users/" + f.member + "/plugin-grants", `{"grants":[],"future":{"x":true}}`, "application/json", 403},
		{"grant case-sensitive known field", "PUT", "/api/v1/users/" + f.member + "/plugin-grants", `{"Grants":[]}`, "application/json", 422},
		{"grant duplicate known field", "PUT", "/api/v1/users/" + f.member + "/plugin-grants", `{"grants":[],"grants":[]}`, "application/json", 422},
		{"grant nested null string", "PUT", "/api/v1/users/" + f.member + "/plugin-grants", `{"grants":[{"feature":null,"capability":"view"}]}`, "application/json", 422},
		{"grant invalid path before JSON", "PUT", "/api/v1/users/%ff/plugin-grants", `{}`, "application/json", 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			req.Header.Set("Authorization", "Bearer "+f.memberToken)
			req.Header.Set("Content-Type", tc.media)
			w := httptest.NewRecorder()
			f.handler.ServeHTTP(w, req)
			if w.Code != tc.want {
				t.Fatalf("source JSON boundary: got%d want%d: %s", w.Code, tc.want, w.Body.String())
			}
		})
	}
}

// Pinned02 plugins::api_routes and routes::protected_routes have no body-limit
// override. lib::app merges them before /api/v1 nesting; its final middleware
// does not replace the extractor limit. Cargo.lock pins axum-core0.5.6, whose
// RequestExt::with_limited_body uses DEFAULT_LIMIT=2_097_152 without override.
// This oracle is source composition, not the Go decoder's own constant.
func TestPluginSourceComposedJSONLimitBeforeHandlerRoot(t *testing.T) {
	const sourceLimit = 2_097_152
	f := newFixture(t)
	if err := f.grants.SetGrants(context.Background(), f.member, []access.Grant{{Feature: access.Settings, Capability: access.Admin}, {Feature: access.Users, Capability: access.Admin}}); err != nil {
		t.Fatal(err)
	}
	for _, route := range []struct{ name, method, path, prefix string }{
		{"install", "POST", "/api/v1/plugin-admin/install", `{"source":"unused","future":"`},
		{"grants", "PUT", "/api/v1/users/" + f.member + "/plugin-grants", `{"grants":[],"future":"`},
	} {
		for _, n := range []int{sourceLimit - 1, sourceLimit, sourceLimit + 1} {
			body := route.prefix + strings.Repeat("x", n-len(route.prefix)-2) + `"}`
			if len(body) != n {
				t.Fatal("boundary fixture byte length")
			}
			want := 403
			if n > sourceLimit {
				want = 413
			}
			req := httptest.NewRequest(route.method, route.path, strings.NewReader(body))
			req.Header.Set("Authorization", "Bearer "+f.memberToken)
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			f.handler.ServeHTTP(w, req)
			if w.Code != want {
				t.Fatalf("%s source limit bytes%d: got%d want%d: %s", route.name, n, w.Code, want, w.Body.String())
			}
		}
	}
}
