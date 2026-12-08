package sharemanagement

import (
	"context"
	"net/http"
	"net/http/httptest"
	"otto/internal/auth"
	"strings"
	"testing"
)

func TestEmailSenderHTTPSourceMethodsAndHumanClass(t *testing.T) {
	f := newShareFixture(t)
	a := auth.Context{RealUser: f.owner, EffectiveUser: f.owner}
	h, e := NewHTTP(HTTPOptions{Lifecycle: context.Background(), Service: f.s, Resolve: func(*http.Request) (auth.Context, error) { return a, nil }, Guard: func(*http.Request, auth.Context, string) error { return nil }})
	if e != nil {
		t.Fatal(e)
	}
	defer h.Close()
	call := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := call("GET", "/api/v1/email-sender", ""); w.Code != 200 || w.Body.String() != `{"verified":false}` {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := call("DELETE", "/api/v1/email-sender", ""); w.Code != 405 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := call("PUT", "/api/v1/email-sender", `{"gmail_address":4,"app_password":"p"}`); w.Code != 422 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := call("POST", "/api/v1/email-sender/verify", ""); w.Code != 400 || !strings.Contains(w.Body.String(), "no email sender is configured") {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := call("HEAD", "/api/v1/email-sender", ""); w.Code != 200 || w.Body.Len() != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	a.ManagedSessionID = new(string)
	*a.ManagedSessionID = "synthetic-agent"
	if w := call("PUT", "/api/v1/email-sender", `{"gmail_address":4}`); w.Code != 403 || !strings.Contains(w.Body.String(), "administer Otto") {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := call("GET", "/api/v1/email-sender", ""); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
}
