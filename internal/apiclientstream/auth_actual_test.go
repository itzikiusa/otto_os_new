package apiclientstream

import (
	"context"
	ws "github.com/gorilla/websocket"
	"net/http/httptest"
	"otto/internal/auth"
	"otto/internal/identity"
	"strings"
	"testing"
)

func TestStreamActualSelectedStoreBearerAndDisabledActor(t *testing.T) {
	h, _, s := streamFixture(t)
	u, err := identity.New(s).Create(context.Background(), "owned", "fixture-not-used-for-login", "Owned", true)
	if err != nil {
		t.Fatal(err)
	}
	a := auth.New(s)
	token, err := a.Issue(context.Background(), u.ID)
	if err != nil {
		t.Fatal(err)
	}
	h.o.Authenticator = a
	server := httptest.NewServer(h)
	defer server.Close()
	d := ws.Dialer{Subprotocols: []string{"otto-bearer", token}}
	target := "ws" + strings.TrimPrefix(server.URL, "http") + "/ws/api-client/stream?workspace_id=w"
	c, _, err := d.Dial(target, nil)
	if err != nil {
		t.Fatal(err)
	}
	c.WriteJSON(map[string]any{"action": "open", "kind": "owned-unknown", "request": map[string]any{"method": "GET", "url": "https://owned.invalid"}})
	var msg map[string]any
	if err = c.ReadJSON(&msg); err != nil || msg["message"] != "unknown kind: owned-unknown" {
		t.Fatal(msg, err)
	}
	c.Close()
	if _, err = s.Writer.Exec(`UPDATE users SET disabled=1 WHERE id=?`, u.ID); err != nil {
		t.Fatal(err)
	}
	c, resp, err := d.Dial(target, nil)
	if c != nil {
		c.Close()
	}
	if err == nil || resp == nil || resp.StatusCode != 401 {
		t.Fatal(resp, err)
	}
}
