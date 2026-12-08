package daemon

import (
	"context"
	ws "github.com/gorilla/websocket"
	"net/http"
	"net/http/httptest"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workspaces"
	"strings"
	"testing"
)

func TestReviewMountedAPIStreamOuterHostAndCORSOnUpgrade(t *testing.T) {
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Secrets = secrets.NewFileStore(t.TempDir()) })
	owner, token := seedAccount(t, f, "host-interaction-root", true)
	space, err := workspaces.New(f.store).Create(context.Background(), "Private host boundary", t.TempDir(), owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(f.app.handler)
	defer server.Close()
	target := "ws" + strings.TrimPrefix(server.URL, "http") + "/ws/api-client/stream?workspace_id=" + space.ID
	dial := ws.Dialer{Subprotocols: []string{"otto-bearer", token}}
	for _, tc := range []struct {
		name, origin, host string
		status             int
		allow              string
	}{
		{"allowed-source-origin", "http://localhost:5173", "", 101, "http://localhost:5173"},
		{"untrusted-origin-withholds-cors-not-handshake", "https://untrusted.example.test", "", 101, ""},
		{"host-before-upgrade", "http://localhost:5173", "rebind.example.test", 421, "http://localhost:5173"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			headers := http.Header{"Origin": []string{tc.origin}}
			if tc.host != "" {
				headers.Set("Host", tc.host)
			}
			conn, reply, e := dial.Dial(target, headers)
			if conn != nil {
				defer conn.Close()
			}
			if reply == nil || reply.StatusCode != tc.status {
				t.Fatalf("status reply=%v err=%v", reply, e)
			}
			if tc.status == 101 && e != nil {
				t.Fatal(e)
			}
			if tc.status != 101 {
				defer reply.Body.Close()
			}
			if got := reply.Header.Get("Access-Control-Allow-Origin"); got != tc.allow {
				t.Errorf("source CorsLayer must wrap actual upgrade, got %q want %q", got, tc.allow)
			}
			if !strings.Contains(strings.ToLower(reply.Header.Get("Vary")), "origin") {
				t.Error("source upgrade Vary missing", reply.Header)
			}
		})
	}
	// Source CORS preflight is outside HostGuard/auth/upgrade; ordinary Postman
	// response remains governed by the same outer CORS layer.
	for _, path := range []string{"/ws/api-client/stream?workspace_id=" + space.ID, "/api/v1/workspaces/" + space.ID + "/api-client/postman/sync"} {
		reply := call(t, f.app.handler, "OPTIONS", path, "", "", func(r *http.Request) { r.Host = "rebind.example.test"; r.Header.Set("Origin", "http://localhost:5173") })
		status(t, reply, 200)
		if reply.Header().Get("Access-Control-Allow-Origin") != "http://localhost:5173" {
			t.Error(reply.Header())
		}
	}
	reply := call(t, f.app.handler, "POST", "/api/v1/workspaces/"+space.ID+"/api-client/postman/sync", `{}`, token, func(r *http.Request) { r.Header.Set("Origin", "http://localhost:5173") })
	status(t, reply, 400)
	if reply.Header().Get("Access-Control-Allow-Origin") != "http://localhost:5173" {
		t.Error("Postman positive control lost CORS", reply.Header())
	}
}
