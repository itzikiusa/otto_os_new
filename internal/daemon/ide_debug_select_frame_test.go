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

func TestLocalDebugSelectFrameKeepsPauseAndRejectsStaleFrameHandles(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	host, adapter := net.Pipe()
	t.Cleanup(func() { _ = host.Close(); _ = adapter.Close() })
	deadline, _ := ctx.Deadline()
	_ = host.SetDeadline(deadline)
	_ = adapter.SetDeadline(deadline)
	peer := idedap.NewPeer(host, host)
	s := &localDebugSession{
		id: "session", owner: "owner", life: ctx, cancel: cancel, configured: true, peer: peer,
		stopping: make(chan struct{}), changed: make(chan struct{}), done: make(chan struct{}),
		snapshot: localDebugSnapshot{ID: "session", State: "running"},
	}
	c := &localDebugController{life: ctx, active: s}
	owner := auth.Context{EffectiveUser: identity.User{ID: "owner", IsRoot: true}}
	foreign := auth.Context{EffectiveUser: identity.User{ID: "foreign", IsRoot: true}}
	post := func(actor auth.Context, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(context.WithValue(ctx, resolvedFeatureKey{}, actor),
			http.MethodPost, localDebugSessionsPath+"/session/command", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		localDebugHTTP{controller: c}.ServeHTTP(response, req)
		return response
	}
	requireCode := func(response *httptest.ResponseRecorder, code int) {
		t.Helper()
		if response.Code != code {
			t.Fatalf("want status %d, got %d %s", code, response.Code, response.Body)
		}
	}
	waitProjection := func(generation uint32) localDebugSnapshot {
		t.Helper()
		snapshot, err := c.Snapshot(owner, "session")
		for err == nil && (snapshot.StopSeq != generation || snapshot.ActiveFrame == nil) {
			snapshot, err = c.NextSnapshot(ctx, owner, "session", snapshot.Revision)
		}
		if err != nil {
			t.Fatal(err)
		}
		return snapshot
	}
	notifyStop := func(thread int64) {
		s.notice(idedap.Message{Type: "event", Event: "stopped",
			Body: json.RawMessage(fmt.Sprintf(`{"threadId":%d,"reason":"breakpoint"}`, thread))})
	}
	peerDone, adapterDone := make(chan error, 1), make(chan error, 1)
	variableSeen, releaseVariable := make(chan struct{}), make(chan struct{})
	staleRequestSeen, releaseStaleReply := make(chan struct{}), make(chan struct{})
	go func() { peerDone <- peer.Serve(ctx) }()
	go func() {
		adapterDone <- scriptLocalFrameSelection(ctx, adapter, variableSeen, releaseVariable, staleRequestSeen, releaseStaleReply)
	}()
	notifyStop(7)
	first := waitProjection(1)
	if len(first.StackFrames) != 2 || first.ActiveFrame == nil || *first.ActiveFrame != first.StackFrames[0].ID {
		t.Fatalf("initial stack projection: %+v", first.Stop)
	}
	caller := first.StackFrames[1].ID
	chooseCaller := fmt.Sprintf(`{"action":"select_frame","thread_id":7,"frame_id":%d}`, caller)
	requireCode(post(foreign, chooseCaller), http.StatusNotFound)
	requireCode(post(owner, `{"action":"select_frame"}`), http.StatusBadRequest)
	requireCode(post(owner, `{"action":"select_frame","thread_id":99}`), http.StatusBadRequest)
	requireCode(post(owner, fmt.Sprintf(`{"action":"select_frame","thread_id":12,"frame_id":%d}`, caller)), http.StatusBadRequest)
	oldVariables := make(chan error, 1)
	go func() {
		_, err := c.Variables(ctx, owner, "session", 51)
		oldVariables <- err
	}()
	select {
	case <-variableSeen:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	requireCode(post(owner, chooseCaller), http.StatusOK)
	close(releaseVariable)
	select {
	case err := <-oldVariables:
		if err == nil {
			t.Fatal("an outstanding variable read from the prior frame succeeded")
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	selected := waitProjection(1)
	if selected.State != "paused" || selected.PausedLine == nil || *selected.PausedLine != 4 ||
		selected.SelectedFrameLine == nil || *selected.SelectedFrameLine != 8 ||
		selected.ActiveFrame == nil || *selected.ActiveFrame != caller ||
		len(selected.Scopes) != 1 || selected.Scopes[0].VariablesReference != 82 {
		t.Fatalf("caller selection changed the pause or missed its scopes: %+v", selected.Stop)
	}
	for _, stale := range []int64{51, 76} {
		if _, err := c.Variables(ctx, owner, "session", stale); err == nil {
			t.Fatalf("prior frame's variable reference %d stayed authorized", stale)
		}
	}
	requireCode(post(owner, `{"action":"select_frame","thread_id":12}`), http.StatusOK)
	switched := waitProjection(1)
	if switched.ActiveThread == nil || *switched.ActiveThread != 12 ||
		switched.PausedLine == nil || *switched.PausedLine != 21 ||
		switched.SelectedFrameLine == nil || *switched.SelectedFrameLine != 21 ||
		len(switched.StackFrames) != 2 || switched.ActiveFrame == nil || *switched.ActiveFrame != switched.StackFrames[1].ID {
		t.Fatalf("thread selection did not pick its top source frame: %+v", switched.Stop)
	}
	requireCode(post(owner, chooseCaller), http.StatusBadRequest)

	inFlight := make(chan *httptest.ResponseRecorder, 1)
	frameOnly := fmt.Sprintf(`{"action":"select_frame","frame_id":%d}`, *switched.ActiveFrame)
	go func() { inFlight <- post(owner, frameOnly) }()
	select {
	case <-staleRequestSeen:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	notifyStop(7)
	close(releaseStaleReply)
	select {
	case response := <-inFlight:
		requireCode(response, http.StatusConflict)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	fresh := waitProjection(2)
	s.tasks.Wait()
	if fresh.ActiveFrame == nil || *fresh.ActiveFrame == caller ||
		fresh.PausedLine == nil || *fresh.PausedLine != 30 {
		t.Fatalf("stale selection survived a new stop using a recycled adapter frame: %+v", fresh.Stop)
	}
	requireCode(post(owner, chooseCaller), http.StatusBadRequest)
	requireCode(post(owner, frameOnly), http.StatusBadRequest)
	select {
	case err := <-adapterDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	_ = host.Close()
	select {
	case <-peerDone:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func scriptLocalFrameSelection(ctx context.Context, conn net.Conn, variableSeen chan<- struct{}, releaseVariable <-chan struct{}, staleSeen chan<- struct{}, releaseReply <-chan struct{}) error {
	reader := bufio.NewReader(conn)
	const threads = `{"threads":[{"id":7,"name":"goroutine 7"},{"id":12,"name":"goroutine 12"}]}`
	send := func(request idedap.Message, body string) error {
		ok := true
		reply, err := json.Marshal(idedap.Message{Type: "response", Command: request.Command, RequestSeq: request.Seq,
			Success: &ok, Body: json.RawMessage(body)})
		if err != nil {
			return err
		}
		return lsp.WriteMessage(conn, reply)
	}
	var pendingVariable idedap.Message
	for _, exchange := range []struct {
		command, arg string
		value        int64
		body         string
		hold         bool
	}{
		{"threads", "", 0, threads, false},
		{"stackTrace", "threadId", 7, `{"stackFrames":[{"id":11,"line":4,"source":{"path":"/fixture/main.go"}},{"id":12,"line":8,"source":{"path":"/fixture/caller.go"}}]}`, false},
		{"scopes", "frameId", 11, `{"scopes":[{"name":"Locals","variablesReference":51}]}`, false},
		{"variables", "variablesReference", 51, "", false},
		{"scopes", "frameId", 12, `{"scopes":[{"name":"Locals","variablesReference":82}]}`, false},
		{"stackTrace", "threadId", 12, `{"stackFrames":[{"id":21,"line":1},{"id":22,"line":21,"source":{"path":"/fixture/worker.go"}}]}`, false},
		{"scopes", "frameId", 22, `{"scopes":[{"name":"Locals","variablesReference":92}]}`, false},
		{"scopes", "frameId", 22, `{"scopes":[{"name":"Locals","variablesReference":99}]}`, true},
		{"threads", "", 0, threads, false},
		{"stackTrace", "threadId", 7, `{"stackFrames":[{"id":12,"line":30,"source":{"path":"/fixture/main.go"}}]}`, false},
		{"scopes", "frameId", 12, `{"scopes":[{"name":"Locals","variablesReference":101}]}`, false},
	} {
		payload, err := lsp.ReadMessage(reader)
		if err != nil {
			return err
		}
		var request idedap.Message
		if json.Unmarshal(payload, &request) != nil || request.Type != "request" || request.Command != exchange.command {
			return fmt.Errorf("expected only %s, got %s", exchange.command, payload)
		}
		if exchange.arg != "" {
			var args map[string]int64
			if json.Unmarshal(request.Arguments, &args) != nil || args[exchange.arg] != exchange.value {
				return fmt.Errorf("expected %s=%d, got %s", exchange.arg, exchange.value, request.Arguments)
			}
		}
		if exchange.command == "variables" {
			pendingVariable = request
			close(variableSeen)
			continue
		}
		if exchange.hold {
			close(staleSeen)
			select {
			case <-releaseReply:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		if err := send(request, exchange.body); err != nil {
			return err
		}
		if pendingVariable.Seq != 0 {
			select {
			case <-releaseVariable:
			case <-ctx.Done():
				return ctx.Err()
			}
			if err := send(pendingVariable, `{"variables":[{"name":"old child","value":"stale","variablesReference":76}]}`); err != nil {
				return err
			}
			pendingVariable = idedap.Message{}
		}
	}
	return nil
}
