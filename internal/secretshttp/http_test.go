package secretshttp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/secrets"
	"strings"
	"testing"
)

type managedFake struct {
	st            secrets.Status
	secure, reset int
	err           error
	aside         string
}

func (f *managedFake) Status() secrets.Status { return f.st }
func (f *managedFake) MigrateToEncrypted() (secrets.RuntimeMigrationReport, error) {
	f.secure++
	return secrets.RuntimeMigrationReport{Migrated: 3, Total: 4, DurationMS: 2}, f.err
}
func (f *managedFake) ResetStore() (string, error) { f.reset++; return f.aside, f.err }
func person() auth.Context {
	u := identity.User{ID: "root", IsRoot: true}
	return auth.Context{RealUser: u, EffectiveUser: u}
}
func call(t *testing.T, h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}
func TestAllSecretsRoutesRootHumanFailClosed(t *testing.T) {
	for _, route := range []struct{ method, path, body string }{{"GET", "/api/v1/admin/secrets/status", ""}, {"POST", "/api/v1/admin/secrets/secure", `{"confirm":true}`}, {"POST", "/api/v1/admin/secrets/reset-store", `{"confirm":true}`}} {
		for _, kind := range []string{"nonroot", "managed", "mcp-session", "mcp-only", "share", "unauthenticated"} {
			t.Run(route.path+kind, func(t *testing.T) {
				a := person()
				var resolveErr error
				id := "session"
				switch kind {
				case "nonroot":
					a.EffectiveUser.IsRoot = false
				case "managed":
					a.ManagedSessionID = &id
				case "mcp-session":
					a.MCPSessionID = &id
				case "mcp-only":
					a.MCPOnly = true
				case "share":
					a.Scope = &auth.SessionScope{}
				case "unauthenticated":
					resolveErr = core.Error{Kind: core.Unauthorized}
				}
				touch := 0
				h, e := New(Options{Resolve: func(*http.Request) (auth.Context, error) { return a, resolveErr }, Control: func() ManagedStore { touch++; return &managedFake{} }})
				if e != nil {
					t.Fatal(e)
				}
				w := call(t, h, route.method, route.path, route.body)
				want := 403
				if kind == "unauthenticated" {
					want = 401
				}
				if w.Code != want || touch != 0 {
					t.Fatalf("status=%d touches=%d %s", w.Code, touch, w.Body.String())
				}
			})
		}
	}
	if _, e := New(Options{}); e == nil {
		t.Fatal("missing resolver allowed")
	}
}
func TestDynamicStatusAndConfirmedAuditedWrites(t *testing.T) {
	f := &managedFake{st: secrets.Status{Mode: secrets.Plaintext, PlaintextFile: true, PlaintextEntries: 69, KeyState: "not_loaded", MigrationAvailable: true}, aside: "/fixture/secrets.enc.orphaned-1"}
	var audits []AuditEntry
	var active ManagedStore = f
	h, e := New(Options{Resolve: func(*http.Request) (auth.Context, error) { return person(), nil }, Control: func() ManagedStore { return active }, Audit: func(_ context.Context, a AuditEntry) { audits = append(audits, a) }})
	if e != nil {
		t.Fatal(e)
	}
	w := call(t, h, "GET", "/api/v1/admin/secrets/status", "")
	if w.Code != 200 || strings.Contains(w.Body.String(), "password") {
		t.Fatal(w.Code, w.Body.String())
	}
	var st secrets.Status
	if json.Unmarshal(w.Body.Bytes(), &st) != nil || st.PlaintextEntries != 69 {
		t.Fatal(w.Body.String())
	}
	for _, path := range []string{"secure", "reset-store"} {
		for _, body := range []string{`{}`, `{"confirm":false}`} {
			w = call(t, h, "POST", "/api/v1/admin/secrets/"+path, body)
			if w.Code != 400 {
				t.Fatal(w.Code, w.Body.String())
			}
		}
	}
	if len(audits) != 0 || f.secure+f.reset != 0 {
		t.Fatal("unconfirmed side effect")
	}
	w = call(t, h, "POST", "/api/v1/admin/secrets/secure", `{"confirm":true}`)
	if w.Code != 200 || f.secure != 1 || len(audits) != 1 || audits[0].Action != "secrets.secure" || audits[0].UserID != "root" {
		t.Fatal(w.Code, audits)
	}
	w = call(t, h, "POST", "/api/v1/admin/secrets/reset-store", `{"confirm":true}`)
	if w.Code != 200 || f.reset != 1 || audits[1].Action != "secrets.reset_store" {
		t.Fatal(w.Code, audits)
	}
	active = nil
	w = call(t, h, "GET", "/api/v1/admin/secrets/status", "")
	if w.Code != 404 {
		t.Fatal(w.Code)
	}
	w = call(t, h, "POST", "/api/v1/admin/secrets/secure", `{"confirm":true}`)
	if w.Code != 404 || len(audits) != 2 {
		t.Fatal("missing control attempted operation")
	}
}
func TestErrorMappingAuditsAndNullReset(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want int
	}{{secrets.ErrLocked, 502}, {secrets.ErrMissing, 409}, {secrets.ErrConflict, 409}, {secrets.ErrInvalid, 400}, {errors.New("fixture failure"), 500}} {
		f := &managedFake{err: tc.err}
		var audit AuditEntry
		h, _ := New(Options{Resolve: func(*http.Request) (auth.Context, error) { return person(), nil }, Control: func() ManagedStore { return f }, Audit: func(_ context.Context, a AuditEntry) { audit = a }})
		w := call(t, h, "POST", "/api/v1/admin/secrets/secure", `{"confirm":true}`)
		if w.Code != tc.want || audit.Action != "secrets.secure_failed" {
			t.Fatal(w.Code, tc.want, audit)
		}
		w = call(t, h, "POST", "/api/v1/admin/secrets/reset-store", `{"confirm":true}`)
		if w.Code != tc.want || audit.Action != "secrets.reset_store_failed" {
			t.Fatal(w.Code, tc.want, audit)
		}
	}
	f := &managedFake{}
	h, _ := New(Options{Resolve: func(*http.Request) (auth.Context, error) { return person(), nil }, Control: func() ManagedStore { return f }})
	w := call(t, h, "POST", "/api/v1/admin/secrets/reset-store", `{"confirm":true}`)
	if w.Code != 200 || w.Body.String() != `{"set_aside":null}` {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call(t, h, "HEAD", "/api/v1/admin/secrets/status", "")
	if w.Code != 200 || w.Body.Len() != 0 {
		t.Fatal("HEAD", w.Code, w.Body.String())
	}
}
func TestJSONExtractionAndWithheldRoot(t *testing.T) {
	f := &managedFake{}
	h, _ := New(Options{Resolve: func(*http.Request) (auth.Context, error) { return person(), nil }, Control: func() ManagedStore { return f }})
	for _, tc := range []struct {
		body string
		want int
	}{{`{"confirm":null}`, 422}, {`{"confirm":"true"}`, 422}, {`{"confirm":true,"confirm":true}`, 422}, {`[]`, 400}, {`[null]`, 422}, {`{"confirm":`, 400}, {`{"confirm":true} {}`, 400}} {
		w := call(t, h, "POST", "/api/v1/admin/secrets/secure", tc.body)
		if w.Code != tc.want {
			t.Fatal(tc, w.Code, w.Body.String())
		}
		// serde_derive's visit_seq applies #[serde(default)] when [] omits
		// confirm; the handler then rejects the resulting false value.
		if tc.body == `[]` && w.Body.String() != `{"code":"invalid","message":"invalid: securing secrets requires an explicit confirm: true"}` {
			t.Fatal("defaulted positional confirmation", w.Body.String())
		}
	}
	r := httptest.NewRequest("POST", "/api/v1/admin/secrets/secure", strings.NewReader(`{"confirm":true}`))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 415 || f.secure != 0 {
		t.Fatal("media rejection", w.Code)
	}
	r = httptest.NewRequest("GET", "/api/v1/admin/secrets/status", nil)
	r = r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{RootWithheld: true}))
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal("withheld root", w.Code)
	}
	h, _ = New(Options{Resolve: func(*http.Request) (auth.Context, error) { return person(), nil }, Control: func() ManagedStore { var c *secrets.Control; return c }})
	w = call(t, h, "GET", "/api/v1/admin/secrets/status", "")
	if w.Code != 404 {
		t.Fatal("typed nil control", w.Code)
	}
}

func TestOversizeWhitespaceBeforeJSONIs413(t *testing.T) {
	f := &managedFake{}
	h, _ := New(Options{Resolve: func(*http.Request) (auth.Context, error) { return person(), nil }, Control: func() ManagedStore { return f }})
	w := call(t, h, "POST", "/api/v1/admin/secrets/secure", strings.Repeat(" ", 2<<20)+`{"confirm":true}`)
	if w.Code != 413 || f.secure != 0 {
		t.Fatal(w.Code, f.secure)
	}
}
func TestSharedSourceJSONExtractorShapes(t *testing.T) {
	f := &managedFake{}
	h, _ := New(Options{Resolve: func(*http.Request) (auth.Context, error) { return person(), nil }, Control: func() ManagedStore { return f }})
	for _, body := range []string{`[true]`, "{\"confirm\":true,\"unknown\":\"\xff\"}"} {
		w := call(t, h, "POST", "/api/v1/admin/secrets/secure", body)
		if w.Code != 200 {
			t.Fatal("source serde-compatible confirm shape refused", w.Code, w.Body.String())
		}
	}
	r := httptest.NewRequest("POST", "/api/v1/admin/secrets/secure", strings.NewReader(`{"confirm":true}`))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 415 || w.Body.String() != "Expected request with `Content-Type: application/json`" || w.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Fatal("source Axum rejection differs", w.Code, w.Body.String())
	}
}

func TestSourceSecretJSONExtractionPrecedesHandlerRootGate(t *testing.T) {
	for _, path := range []string{"/api/v1/admin/secrets/secure", "/api/v1/admin/secrets/reset-store"} {
		a := person()
		a.EffectiveUser.IsRoot = false
		touch := 0
		h, e := New(Options{Resolve: func(*http.Request) (auth.Context, error) { return a, nil }, Control: func() ManagedStore { touch++; return &managedFake{} }})
		if e != nil {
			t.Fatal(e)
		}
		if w := call(t, h, "POST", path, `{"confirm":"bad"}`); w.Code != 422 || touch != 0 {
			t.Fatal(w.Code, touch, w.Body.String())
		}
		if w := call(t, h, "POST", path, `{"confirm":false}`); w.Code != 403 || touch != 0 {
			t.Fatal("semantic confirmation moved before root", w.Code, touch, w.Body.String())
		}
		// The actual host denies credential classes before this extractor. A
		// resolver refusal must still win over a malformed JSON/body media failure.
		denied, e := New(Options{Resolve: func(*http.Request) (auth.Context, error) {
			return auth.Context{}, core.Error{Kind: core.Forbidden, Detail: "source credential class denied"}
		}, Control: func() ManagedStore { touch++; return &managedFake{} }})
		if e != nil {
			t.Fatal(e)
		}
		if w := call(t, denied, "POST", path, `{`); w.Code != 403 || touch != 0 {
			t.Fatal(w.Code, touch, w.Body.String())
		}
	}
}
