package authhttp_test

import (
	"context"
	"database/sql"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMethodFallbackBypassesAuthLikeAxumRouteLayer(t *testing.T) {
	f := setup(t)
	for _, tc := range []struct{ method, path, allow string }{
		{"OPTIONS", "/api/v1/auth/me", "GET,HEAD"},
		{"PUT", "/api/v1/auth/tokens", "GET,HEAD,POST"},
		{"HEAD", "/api/v1/auth/login", "POST"},
	} {
		w := f.call(t, tc.method, tc.path, "", "")
		status(t, w, 405)
		if w.Header().Get("Allow") != tc.allow || w.Body.Len() != 0 {
			t.Fatalf("fallback %s %s: %+v %q", tc.method, tc.path, w.Header(), w.Body.String())
		}
	}
}
func TestEscapedIDDecodedOnceAfterRouteMatching(t *testing.T) {
	f := setup(t)
	token := root(t, f)
	w := f.call(t, "POST", "/api/v1/auth/tokens", `{}`, token)
	status(t, w, 200)
	var id string
	if e := f.store.Reader.QueryRowContext(context.Background(), `SELECT id FROM auth_sessions WHERE kind='api'`).Scan(&id); e != nil {
		t.Fatal(e)
	}
	escaped := fmt.Sprintf("%%%02X", id[0]) + id[1:]
	w = f.call(t, "DELETE", "/api/v1/auth/tokens/"+escaped, "", token)
	status(t, w, 204)
	// Encoded slash is part of the captured ID, not a second routing segment.
	w = f.call(t, "POST", "/api/v1/auth/tokens", `{}`, token)
	status(t, w, 200)
	e := f.store.WithWrite(context.Background(), func(tx *sql.Tx) error {
		_, e := tx.Exec(`UPDATE auth_sessions SET id='slash/token' WHERE kind='api'`)
		return e
	})
	if e != nil {
		t.Fatal(e)
	}
	w = f.call(t, "DELETE", "/api/v1/auth/tokens/slash%2Ftoken", "", token)
	status(t, w, 204)
	w = f.call(t, "DELETE", "/api/v1/auth/tokens/%FF", "", token)
	status(t, w, 400)
	if w.Body.String() != "Invalid URL: Invalid UTF-8 in `id`" {
		t.Fatalf("path rejection %q", w.Body.String())
	}
}
func TestKnownInvalidUnicodeDoesNotCreateAnAccount(t *testing.T) {
	f := setup(t)
	for _, body := range []string{`{"password":"correct password","display_name":"\ud800"}`, "{\"password\":\"correct password\",\"display_name\":\"\xff\"}"} {
		w := f.call(t, "POST", "/api/v1/onboarding/root", body, "")
		status(t, w, 400)
	}
	n, e := f.users.Count(context.Background())
	if e != nil || n != 0 {
		t.Fatalf("invalid Unicode persisted: count=%d err=%v", n, e)
	}
}
func TestHEADPreservesRepresentationLengthWithNoResponseBody(t *testing.T) {
	f := setup(t)
	token := root(t, f)
	get := f.call(t, "GET", "/api/v1/auth/me", "", token)
	head := f.call(t, "HEAD", "/api/v1/auth/me", "", token)
	status(t, head, 200)
	if head.Body.Len() != 0 || get.Header().Get("Content-Length") != head.Header().Get("Content-Length") {
		t.Fatalf("HEAD changed representation: get %+v head %+v", get.Header(), head.Header())
	}
	r := httptest.NewRequest("POST", "/api/v1/onboarding/root", strings.NewReader(`{}`))
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	if w.Body.String() != "Expected request with `Content-Type: application/json`" {
		t.Fatalf("media rejection %q", w.Body.String())
	}
}
