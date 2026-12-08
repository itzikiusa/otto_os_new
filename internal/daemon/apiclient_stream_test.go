package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	ws "github.com/gorilla/websocket"
	"otto/internal/apiclient"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workspaces"
)

func TestIntegratedAPIStreamSubprotocolAuthAndActualExecutorRouting(t *testing.T) {
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Secrets = secrets.NewFileStore(t.TempDir()) })
	owner, token := seedAccount(t, f, "stream-mounted-owner", true)
	workspace, err := workspaces.New(f.store).Create(context.Background(), "Private stream", t.TempDir(), owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.store.Writer.Exec(`UPDATE workspaces SET settings_json='{"api_client":{"allow_local":true}}' WHERE id=?`, workspace.ID); err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") != "Otto-ApiClient/1.0" {
			t.Error("actual shared client not used")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: actual-private-peer\n\n"))
	}))
	defer upstream.Close()
	server := httptest.NewServer(f.app.handler)
	defer server.Close()
	target := "ws" + strings.TrimPrefix(server.URL, "http") + "/ws/api-client/stream?workspace_id=" + workspace.ID
	_, response, err := ws.DefaultDialer.Dial(target+"&token="+token, nil)
	if err == nil {
		t.Fatal("URL credential authenticated")
	}
	if response == nil || response.StatusCode != 401 {
		t.Fatalf("missing subprotocol auth: %v %v", response, err)
	}
	response.Body.Close()
	dial := ws.Dialer{Subprotocols: []string{"otto-bearer", token}}
	conn, _, err := dial.Dial(target, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if err = conn.WriteJSON(map[string]any{"action": "open", "kind": "sse", "request": map[string]any{"method": "GET", "url": upstream.URL}}); err != nil {
		t.Fatal(err)
	}
	seen := false
	for i := 0; i < 4; i++ {
		_, raw, e := conn.ReadMessage()
		if e != nil {
			t.Fatal(e)
		}
		var frame map[string]any
		if e = json.Unmarshal(raw, &frame); e != nil {
			t.Fatal(e)
		}
		if frame["data"] == "actual-private-peer" {
			seen = true
			break
		}
	}
	if !seen {
		t.Fatal("actual SSE data not routed")
	}
	rows, err := f.app.apiClient.repo.ListHistory(context.Background(), workspace.ID, apiclient.HistoryQuery{Limit: 10})
	if err != nil || len(rows) != 0 {
		t.Fatal("stream must not create REST history", len(rows), err)
	}
}

func TestIntegratedAPIStreamCloseJoinsHijackedAwaitingOpen(t *testing.T) {
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Secrets = secrets.NewFileStore(t.TempDir()) })
	owner, token := seedAccount(t, f, "stream-close-owner", true)
	workspace, err := workspaces.New(f.store).Create(context.Background(), "Private close", t.TempDir(), owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(f.app.handler)
	defer server.Close()
	dial := ws.Dialer{Subprotocols: []string{"otto-bearer", token}}
	conn, _, err := dial.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/ws/api-client/stream?workspace_id="+workspace.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	done := make(chan error, 1)
	go func() { done <- f.app.apiClient.Close() }()
	select {
	case err = <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Close blocked on admitted hijacked stream")
	}
	conn.SetReadDeadline(time.Now().Add(time.Second))
	if _, _, err = conn.ReadMessage(); err == nil {
		t.Fatal("hijacked socket survived Close")
	}
	if err = f.app.apiClient.Close(); err != nil {
		t.Fatal("idempotent Close", err)
	}
}

func TestIntegratedAPIStreamCloseCancelsActiveUpstreamAndFencesAdmission(t *testing.T) {
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Secrets = secrets.NewFileStore(t.TempDir()) })
	owner, token := seedAccount(t, f, "stream-active-owner", true)
	workspace, err := workspaces.New(f.store).Create(context.Background(), "Private active stream", t.TempDir(), owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.store.Writer.Exec(`UPDATE workspaces SET settings_json='{"api_client":{"allow_local":true}}' WHERE id=?`, workspace.ID); err != nil {
		t.Fatal(err)
	}
	canceled := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		close(canceled)
	}))
	defer upstream.Close()
	server := httptest.NewServer(f.app.handler)
	defer server.Close()
	target := "ws" + strings.TrimPrefix(server.URL, "http") + "/ws/api-client/stream?workspace_id=" + workspace.ID
	dial := ws.Dialer{Subprotocols: []string{"otto-bearer", token}}
	conn, _, err := dial.Dial(target, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err = conn.WriteJSON(map[string]any{"action": "open", "kind": "sse", "request": map[string]any{"method": "GET", "url": upstream.URL}}); err != nil {
		t.Fatal(err)
	}
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	var opened map[string]any
	if err = conn.ReadJSON(&opened); err != nil || opened["type"] != "open" {
		t.Fatal(opened, err)
	}
	done := make(chan error, 1)
	go func() { done <- f.app.apiClient.Close() }()
	select {
	case err = <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not join active SSE")
	}
	select {
	case <-canceled:
	case <-time.After(time.Second):
		t.Fatal("upstream body context survived owner Close")
	}
	_, response, err := dial.Dial(target, nil)
	if err == nil || response == nil || response.StatusCode != 503 {
		t.Fatalf("closed admission: %v %v", response, err)
	}
	response.Body.Close()
	if _, err = f.store.Reader.Exec(`SELECT 1`); err != nil {
		t.Fatal("borrowed Store closed", err)
	}
}
