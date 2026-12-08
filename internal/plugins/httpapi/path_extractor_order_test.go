package httpapi

import (
	"context"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"otto/internal/access"
)

// Source plugins.rs enable/disable/remove and routes/grants.rs get_plugin_grants
// extract Path before require_root. Protected auth/feature/method stay outside.
func TestPluginSourcePathExtractionBeforeHandlerRoot(t *testing.T) {
	f := newFixture(t)
	if err := f.grants.SetGrants(context.Background(), f.member, []access.Grant{{Feature: access.Settings, Capability: access.Admin}, {Feature: access.Users, Capability: access.Admin}}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ method, path, param string }{
		{"POST", "/api/v1/plugin-admin/%ff/enable", "slug"},
		{"POST", "/api/v1/plugin-admin/%ff/disable", "slug"},
		{"DELETE", "/api/v1/plugin-admin/%ff", "slug"},
		{"GET", "/api/v1/users/%ff/plugin-grants", "id"},
		{"HEAD", "/api/v1/users/%ff/plugin-grants", "id"},
		{"PUT", "/api/v1/users/%ff/plugin-grants", "id"},
	} {
		t.Run(tc.method+tc.path, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{}`))
			req.Header.Set("Authorization", "Bearer "+f.memberToken)
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			f.handler.ServeHTTP(w, req)
			want := "Invalid URL: Invalid UTF-8 in `" + tc.param + "`"
			if w.Code != 400 {
				t.Fatalf("source Path→root precedence: got%d want400: %s", w.Code, w.Body.String())
			}
			if w.Header().Get("Content-Length") != strconv.Itoa(len(want)) {
				t.Fatalf("path rejection length:%s", w.Header())
			}
			if tc.method == "HEAD" {
				if w.Body.Len() != 0 {
					t.Fatal("HEAD path rejection leaked body")
				}
			} else if w.Body.String() != want {
				t.Fatalf("source path rejection got%q want%q", w.Body.String(), want)
			}
		})
	}
	rows, err := f.manager.Registry().List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatal("rejected path altered plugin registry")
	}
}

func TestPluginSourcePathDecodeOnceAndOuterPolicyPrecedence(t *testing.T) {
	f := newFixture(t)
	request := func(method, path, token string) (int, string) {
		req := httptest.NewRequest(method, path, nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		f.handler.ServeHTTP(w, req)
		return w.Code, w.Body.String()
	}
	if code, _ := request("POST", "/api/v1/plugin-admin/%ff/enable", ""); code != 401 {
		t.Fatalf("auth before Path:%d", code)
	}
	if code, body := request("POST", "/api/v1/plugin-admin/%ff/enable", f.memberToken); code != 403 || !strings.Contains(body, "requires settings:admin") {
		t.Fatalf("feature before Path:%d %s", code, body)
	}
	if err := f.grants.SetGrants(context.Background(), f.member, []access.Grant{{Feature: access.Settings, Capability: access.Admin}, {Feature: access.Users, Capability: access.Admin}}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/v1/plugin-admin/%ff/enable", "/api/v1/users/%ff/plugin-grants"} {
		if code, _ := request("PURGE", path, f.memberToken); code != 405 {
			t.Fatalf("method before Path:%d", code)
		}
	}
	for _, tc := range []struct{ method, path string }{
		{"POST", "/api/v1/plugin-admin/%25ff/enable"},
		{"POST", "/api/v1/plugin-admin/%25ff/disable"},
		{"DELETE", "/api/v1/plugin-admin/%25ff"},
		{"GET", "/api/v1/users/%25ff/plugin-grants"},
	} {
		code, body := request(tc.method, tc.path, f.memberToken)
		if code != 403 || !strings.Contains(body, "requires root") {
			t.Fatalf("percent-decoded string is valid and must reach root once: %s got%d %s", tc.path, code, body)
		}
	}
}
