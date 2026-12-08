package daemon

import (
	"strings"
	"testing"
)

func TestIntegratedAPICookiesActualCallerJarAndRetiredAdmission(t *testing.T) {
	f, token, ws := productMountedFixture(t)
	path := "/api/v1/workspaces/" + ws + "/api-client/cookies"
	status(t, call(t, f.app.handler, "GET", path, "", "", nil), 401)
	for _, method := range []string{"GET", "HEAD", "DELETE"} {
		w := call(t, f.app.handler, method, path, "", token, nil)
		code := 200
		if method == "DELETE" {
			code = 204
		}
		status(t, w, code)
		if method == "GET" && strings.TrimSpace(w.Body.String()) != "[]" {
			t.Fatal(w.Body.String())
		}
		if method == "HEAD" && w.Body.Len() != 0 {
			t.Fatal(w.Body.String())
		}
	}
	// Source protected Router layers authenticate before the method fallback.
	status(t, call(t, f.app.handler, "PURGE", path, "", "", nil), 401)
	w := call(t, f.app.handler, "PURGE", path, "", token, nil)
	status(t, w, 405)
	if w.Header().Get("Allow") != "GET,HEAD,DELETE" {
		t.Fatal("source unsupported-method metadata", w.Header())
	}
	status(t, call(t, f.app.handler, "PURGE", path+"/unknown", "", token, nil), 404)
	f.app.Close()
	status(t, call(t, f.app.handler, "GET", path, "", token, nil), 503)
}
