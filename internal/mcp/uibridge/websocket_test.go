package uibridge

import (
	"context"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"otto/internal/websocket"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ws "github.com/gorilla/websocket"
)

type actualOwners struct{ repo *sessionsrepo.Repo }

func (o actualOwners) SessionOwner(ctx context.Context, id string) (*string, error) {
	s, e := o.repo.Get(ctx, id)
	if e != nil {
		return nil, e
	}
	return &s.CreatedBy, nil
}
func readWire(t *testing.T, c *ws.Conn) map[string]any {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	var v map[string]any
	if e := c.ReadJSON(&v); e != nil {
		t.Fatal(e)
	}
	return v
}
func TestActualEventSocketBindsHumanUIAndExcludesManagedCaller(t *testing.T) {
	ctx := context.Background()
	store, e := state.Open(ctx, filepath.Join(t.TempDir(), "ui-socket.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer store.Close()
	for _, q := range []string{`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES('u','u','synthetic','U',0,'2026-01-01T00:00:00Z')`, `INSERT INTO workspaces(id,name,root_path,archived,created_at) VALUES('ws','Workspace','/outside',0,'2026-01-01T00:00:00Z')`, `INSERT INTO workspace_members(workspace_id,user_id,role) VALUES('ws','u','editor')`, `INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at) VALUES('s1','ws','agent','shell','Fixture','idle','/outside','u','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`} {
		if _, e := store.Writer.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	authority := auth.New(store)
	person, _, e := authority.IssueAPIToken(ctx, "u", nil)
	if e != nil {
		t.Fatal(e)
	}
	managed, _, e := authority.IssueSessionAPIToken(ctx, "u", "s1")
	if e != nil {
		t.Fatal(e)
	}
	b := fixtureBridge(t)
	bus, e := events.NewBus(32)
	if e != nil {
		t.Fatal(e)
	}
	defer bus.Close()
	endpoint, e := websocket.NewEvents(websocket.EventsConfig{Authenticator: authority, Roles: access.NewRoleChecker(store), Owners: actualOwners{sessionsrepo.New(store)}, Bus: bus, BootID: "actual-fixture-boot", RevocationGeneration: func() uint64 { return 0 }, UIBridge: b})
	if e != nil {
		t.Fatal(e)
	}
	server := httptest.NewServer(endpoint)
	defer server.Close()
	defer endpoint.Close()
	dial := func(token string) *ws.Conn {
		d := ws.Dialer{Subprotocols: []string{"otto-bearer", token}}
		c, _, e := d.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/ws/events", nil)
		if e != nil {
			t.Fatal(e)
		}
		return c
	}
	human := dial(person)
	defer human.Close()
	if e := human.WriteMessage(ws.TextMessage, []byte(`{"type":"hello","user_id":"mallory","client_id":"dev","window_id":"w","pane":"main","module":"connections","capabilities":["db_run_query"]}`)); e != nil {
		t.Fatal(e)
	}
	ack := readWire(t, human)
	if ack["type"] != "hello_ack" || ack["boot_id"] != "actual-fixture-boot" {
		t.Fatal("missing real UI bridge acknowledgement")
	}
	conn := ack["conn_id"].(string)
	if docs := b.Docs(); len(docs) != 1 || docs[0].UserID != "u" {
		t.Fatal("page-selected owner escaped authentication")
	}
	agent := dial(managed)
	defer agent.Close()
	for _, raw := range []string{`{"type":"hello","client_id":"spoof","window_id":"spoof","pane":"main","capabilities":["db_run_query"]}`, `{"type":"subscribe","topics":[]}`} {
		if e := agent.WriteMessage(ws.TextMessage, []byte(raw)); e != nil {
			t.Fatal(e)
		}
	}
	if got := readWire(t, agent); got["type"] != "subscribe_ack" {
		t.Fatal("managed session received UI authority")
	}
	if docs := b.Docs(); len(docs) != 1 {
		t.Fatal("managed session registered a UI document")
	}
	result := make(chan error, 1)
	go func() {
		v, e := b.Dispatch(ctx, conn, session(), "db_run_query", nil, time.Second)
		if e == nil && v != nil {
			e = UIError{Code: "fixture", Message: "unexpected result"}
		}
		result <- e
	}()
	command := readWire(t, human)
	if command["type"] != "ui_command" {
		t.Fatal(command["type"])
	}
	if e := b.Complete(command["id"].(string), "u", &conn, Reply{OK: true}); e != nil {
		t.Fatal(e)
	}
	select {
	case e := <-result:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("real socket command did not complete")
	}
}
