package daemon

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	ws "github.com/gorilla/websocket"
	"otto/internal/events"
	"otto/internal/workspaces"
)

func TestIntegratedEventsRouteUsesActualUpgradeExtractorBeforeAuth(t *testing.T) {
	f := integrated(t, nil)
	w := call(t, f.app.handler, "GET", "/ws/events", "", "", nil)
	status(t, w, 400)
	if w.Body.String() != "Connection header did not include 'upgrade'" {
		t.Fatal(w.Body.String())
	}
	w = call(t, f.app.handler, "HEAD", "/ws/events", "", "", nil)
	status(t, w, 405)
}

func TestIntegratedEventsActualBusOwnershipAndShutdown(t *testing.T) {
	f := integrated(t, nil)
	// The real off-startup projector must finish its initially empty backfill
	// before this raw-SQL ownership fixture creates sessions. Otherwise its
	// legitimate workspace WorkGraphUpdated can precede our stream assertions.
	<-f.app.mission.projector.InitialBackfillDone()
	root, token := seedAccount(t, f, "event-root", true)
	viewer, viewerToken := seedAccount(t, f, "event-viewer", false)
	workspace, e := workspaces.New(f.store).Create(context.Background(), "Events", t.TempDir(), root.ID)
	if e != nil {
		t.Fatal(e)
	}
	if e = workspaces.New(f.store).SetMember(context.Background(), workspace.ID, viewer.ID, workspaces.Viewer); e != nil {
		t.Fatal(e)
	}
	if _, e = f.store.Writer.Exec(`INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at,meta_json) VALUES ('private-event-session',?,'agent','claude','Events','exited',?,?,'2026-01-01T00:00:00Z','2026-01-01T00:00:00Z','{}')`, workspace.ID, workspace.RootPath, root.ID); e != nil {
		t.Fatal(e)
	}
	server := httptest.NewServer(f.app.handler)
	defer server.Close()
	dial := func(raw string) *ws.Conn {
		t.Helper()
		d := ws.Dialer{Subprotocols: []string{"otto-bearer", raw}}
		c, _, e := d.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/ws/events", nil)
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() { c.Close() })
		c.SetReadDeadline(time.Now().Add(3 * time.Second))
		if e = c.WriteJSON(map[string]any{"type": "subscribe", "topics": []string{}}); e != nil {
			t.Fatal(e)
		}
		var ack map[string]any
		if e = c.ReadJSON(&ack); e != nil {
			t.Fatal(e)
		}
		if ack["type"] != "subscribe_ack" || ack["boot_id"] != processBootID {
			t.Fatal(ack)
		}
		return c
	}
	adminSocket, viewerSocket := dial(token), dial(viewerToken)
	if _, e = f.app.eventBus.Publish(events.SessionStatus{SessionID: "private-event-session", WorkspaceID: workspace.ID, Status: "idle"}); e != nil {
		t.Fatal(e)
	}
	if _, e = f.app.eventBus.Publish(events.Notice{Title: "ordering sentinel"}); e != nil {
		t.Fatal(e)
	}
	var frame map[string]any
	if e = adminSocket.ReadJSON(&frame); e != nil || frame["type"] != "session_status" {
		t.Fatal(frame, e)
	}
	if e = viewerSocket.ReadJSON(&frame); e != nil || frame["type"] != "notice" {
		t.Fatal("private event escaped session owner policy", frame, e)
	}
	f.app.Close()
	if e = viewerSocket.ReadJSON(&frame); e == nil {
		t.Fatal("hijacked event socket survived application close")
	}
}
