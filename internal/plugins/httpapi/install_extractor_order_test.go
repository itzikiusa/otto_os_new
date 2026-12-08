package httpapi

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"otto/internal/access"
)

// Pinned02 plugins.rs::install extracts Json<InstallReq> before invoking its
// handler-level require_root. Outer authentication/class/global-feature/method
// policy still runs first; these controls must not weaken any of those gates.
func TestPluginSourceInstallJSONExtractionBeforeHandlerRoot(t *testing.T) {
	f := newFixture(t)
	if err := f.grants.SetGrants(context.Background(), f.member, []access.Grant{{Feature: access.Settings, Capability: access.Admin}}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, body, contentType string
		want                    int
	}{
		{"missing source", `{}`, "application/json", 422},
		{"null body", `null`, "application/json", 422},
		{"null source", `{"source":null}`, "application/json", 422},
		{"wrong source type", `{"source":17}`, "application/json", 422},
		{"case-sensitive known field", `{"Source":"unused"}`, "application/json", 422},
		{"duplicate known field", `{"source":"one","source":"two"}`, "application/json", 422},
		{"malformed body", `{`, "application/json", 400},
		{"wrong content type", `{"source":"unused"}`, "text/plain", 415},
		{"valid object reaches root", `{"source":"unused"}`, "application/json", 403},
		{"unknown fields ignored before root", `{"source":"unused","future":{"x":true}}`, "application/json", 403},
		{"source struct sequence reaches root", `["unused"]`, "application/json", 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("POST", "/api/v1/plugin-admin/install", strings.NewReader(tc.body))
			req.Header.Set("Authorization", "Bearer "+f.memberToken)
			req.Header.Set("Content-Type", tc.contentType)
			w := httptest.NewRecorder()
			f.handler.ServeHTTP(w, req)
			if w.Code != tc.want {
				t.Fatalf("source JSON→root precedence: got%d want%d: %s", w.Code, tc.want, w.Body.String())
			}
			if tc.want == 403 && !strings.Contains(w.Body.String(), "requires root") {
				t.Fatalf("valid body must reach actual root gate: %s", w.Body.String())
			}
		})
	}
	rows, err := f.manager.Registry().List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatal("rejected nonroot install altered plugin registry")
	}
}

func TestPluginSourceInstallOuterPolicyAndMethodStillPrecedeJSON(t *testing.T) {
	f := newFixture(t)
	request := func(method, token string) (int, string) {
		req := httptest.NewRequest(method, "/api/v1/plugin-admin/install", strings.NewReader(`{`))
		req.Header.Set("Content-Type", "text/plain")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		f.handler.ServeHTTP(w, req)
		return w.Code, w.Body.String()
	}
	if got, _ := request("POST", ""); got != 401 {
		t.Fatalf("authentication must precede body:%d", got)
	}
	if got, body := request("POST", f.memberToken); got != 403 || !strings.Contains(body, "requires settings:admin") {
		t.Fatalf("feature policy must precede body:%d %s", got, body)
	}
	if err := f.grants.SetGrants(context.Background(), f.member, []access.Grant{{Feature: access.Settings, Capability: access.Admin}}); err != nil {
		t.Fatal(err)
	}
	if got, _ := request("PURGE", f.memberToken); got != 405 {
		t.Fatalf("unsupported method must precede body:%d", got)
	}
}
