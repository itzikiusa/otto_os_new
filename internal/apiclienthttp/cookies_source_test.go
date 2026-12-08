package apiclienthttp

import (
	"net/http"
	"testing"
)

func TestCookieRoutesSourceEditorAuthAndMethodBoundary(t *testing.T) {
	h := setupHTTP(t)
	path := "/api/v1/workspaces/w1/api-client/cookies"
	for _, tc := range []struct {
		method, token string
		code          int
	}{{"GET", "", 401}, {"GET", "viewer", 403}, {"HEAD", "viewer", 403}, {"GET", "root", 200}, {"HEAD", "root", 200}, {"DELETE", "root", 204}, {"GET", "scoped", 403}, {"DELETE", "readonly", 403}, {"POST", "root", 405}} {
		w := call(h, tc.method, path, tc.token, "")
		if w.Code != tc.code {
			t.Fatal(tc, w.Code, w.Body.String())
		}
		if tc.method == "HEAD" && w.Body.Len() != 0 {
			t.Fatal("HEAD body", w.Body.String())
		}
		if tc.code == http.StatusMethodNotAllowed && w.Header().Get("Allow") != "GET,HEAD,DELETE" {
			t.Fatal(w.Header())
		}
	}
	if w := call(h, "GET", path, "root", ""); w.Body.String() != "[]\n" && w.Body.String() != "[]" {
		t.Fatal(w.Body.String())
	}
	for _, p := range []string{path + "/", path + "/other"} {
		if HandlesHTTP(p) {
			t.Fatal(p)
		}
	}
}
