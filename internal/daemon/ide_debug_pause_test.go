package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"otto/internal/auth"
	"otto/internal/idedap"
	"otto/internal/identity"
	"otto/internal/lsp"
)

func TestLocalDebugPauseOneRequestAndStoppedEventOwnsState(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	host, adapter := net.Pipe()
	defer host.Close()
	defer adapter.Close()
	deadline, _ := ctx.Deadline()
	_ = host.SetDeadline(deadline)
	_ = adapter.SetDeadline(deadline)
	peer := idedap.NewPeer(host, host)
	peerDone := make(chan error, 1)
	go func() { peerDone <- peer.Serve(ctx) }()
	defer func() {
		cancel()
		host.Close()
		select {
		case <-peerDone:
		case <-time.After(time.Second):
			t.Error("DAP peer did not close")
		}
	}()
	s := &localDebugSession{
		id: "session", owner: "owner", life: ctx, configured: true, peer: peer,
		stopping: make(chan struct{}), changed: make(chan struct{}),
		snapshot: localDebugSnapshot{ID: "session", State: "running"},
	}
	c := &localDebugController{life: ctx, active: s}
	owner := auth.Context{EffectiveUser: identity.User{ID: "owner", IsRoot: true}}
	foreign := auth.Context{EffectiveUser: identity.User{ID: "foreign", IsRoot: true}}
	post := func(actor auth.Context, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(context.WithValue(ctx, resolvedFeatureKey{}, actor),
			http.MethodPost, localDebugSessionsPath+"/session/command", strings.NewReader(body))
		rec := httptest.NewRecorder()
		localDebugHTTP{controller: c}.ServeHTTP(rec, req)
		return rec
	}
	const pause = `{"action":"pause"}`
	status(t, post(foreign, pause), http.StatusNotFound)
	status(t, post(owner, `{"action":"pause","thread_id":0}`), http.StatusBadRequest)

	seenSecond := make(chan struct{})
	releaseSecond := make(chan struct{})
	adapterDone := make(chan error, 1)
	go func() {
		reader := bufio.NewReader(adapter)
		for i := 0; i < 2; i++ {
			frame, err := lsp.ReadMessage(reader)
			if err != nil {
				adapterDone <- err
				return
			}
			var req struct {
				Seq       int64
				Command   string
				Arguments struct{ ThreadID int64 }
			}
			if err := json.Unmarshal(frame, &req); err != nil || req.Command != "pause" || req.Arguments.ThreadID != 1 {
				adapterDone <- fmt.Errorf("incorrect pause request: %+v (%v)", req, err)
				return
			}
			if i == 1 {
				close(seenSecond)
				select {
				case <-releaseSecond:
				case <-ctx.Done():
					adapterDone <- ctx.Err()
					return
				}
			}
			reply := fmt.Sprintf(`{"type":"response","seq":%d,"request_seq":%d,"command":"pause","success":true}`, i+100, req.Seq)
			if err := lsp.WriteMessage(adapter, []byte(reply)); err != nil {
				adapterDone <- err
				return
			}
		}
		adapterDone <- nil
	}()

	first := post(owner, pause)
	status(t, first, http.StatusOK)
	if jsonBody(t, first)["session"].(map[string]any)["state"] != "running" {
		t.Fatal("Pause acknowledgment invented a stopped state")
	}
	late := make(chan *httptest.ResponseRecorder, 1)
	go func() { late <- post(owner, pause) }()
	select {
	case <-seenSecond:
	case err := <-adapterDone:
		t.Fatalf("adapter stopped before held request: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	status(t, post(owner, pause), http.StatusConflict)

	// Compare the acknowledgment to a newer stop already delivered by the
	// event pipeline. Frame hydration is independently covered by the stop tests.
	s.mu.Lock()
	s.snapshot.State, s.snapshot.StopSeq = "paused", 1
	s.mu.Unlock()
	close(releaseSecond)
	select {
	case result := <-late:
		status(t, result, http.StatusOK)
		row := jsonBody(t, result)["session"].(map[string]any)
		if row["state"] != "paused" || row["stop_seq"] != float64(1) {
			t.Fatalf("late Pause acknowledgment overwrote the stopped state: %v", row)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := <-adapterDone; err != nil {
		t.Fatal(err)
	}
	status(t, post(owner, pause), http.StatusConflict)
}
