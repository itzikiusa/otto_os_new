package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/idedap"
	"otto/internal/identity"
	"otto/internal/lsp"
)

func TestLocalDebugContinueRefusalPreservesStopAndAcceptanceAdvancesGeneration(t *testing.T) {
	testLocalDebugResume(t, "continue", "continue", true)
}

func TestLocalDebugStepOverPreservesStopUntilNextAcknowledgment(t *testing.T) {
	testLocalDebugResume(t, "step_over", "next", true)
}

func TestLocalDebugStepIntoPreservesStopUntilStepInAcknowledgment(t *testing.T) {
	testLocalDebugResume(t, "step_into", "stepIn", true)
}

func TestLocalDebugStepOutPreservesStopUntilStepOutAcknowledgment(t *testing.T) {
	testLocalDebugResume(t, "step_out", "stepOut", false)
}

func testLocalDebugResume(t *testing.T, action, command string, cancelWaitBeforeAck bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	host, adapter := net.Pipe()
	t.Cleanup(func() { _ = host.Close(); _ = adapter.Close() })
	deadline, _ := ctx.Deadline()
	_ = host.SetDeadline(deadline)
	_ = adapter.SetDeadline(deadline)
	stopCtx, cancelStop := context.WithCancel(ctx)
	defer cancelStop()

	peer := idedap.NewPeer(host, host)
	thread, frame, line := int64(7), int64(11), uint32(4)
	s := &localDebugSession{
		id: "session", owner: "owner", life: ctx, cancel: cancel, configured: true,
		stopping: make(chan struct{}), changed: make(chan struct{}), done: make(chan struct{}),
		peer: peer, stopContext: stopCtx, stopCancel: cancelStop, references: map[int64]bool{51: true},
		nextFrameID: frame,
		snapshot: localDebugSnapshot{ID: "session", Revision: 2, StateVersion: 2, State: "paused",
			Stop: idedap.Stop{StopSeq: 1, ActiveThread: &thread, ActiveFrame: &frame, PausedLine: &line,
				Threads:     []idedap.Thread{{ID: 7}, {ID: 12}},
				StackFrames: []idedap.Frame{{ID: frame, Name: "caller", Line: line}},
				Scopes:      []idedap.Scope{{Name: "Locals", VariablesReference: 51}}}},
	}
	c := &localDebugController{life: ctx, active: s}
	owner := auth.Context{EffectiveUser: identity.User{ID: "owner", IsRoot: true}}
	foreign := auth.Context{EffectiveUser: identity.User{ID: "foreign", IsRoot: true}}
	post := func(wait context.Context, actor auth.Context, action string, threadID *int64) *httptest.ResponseRecorder {
		body, _ := json.Marshal(struct {
			Action   string `json:"action"`
			ThreadID *int64 `json:"thread_id,omitempty"`
			FrameID  int64  `json:"frame_id"`
		}{Action: action, ThreadID: threadID, FrameID: frame})
		request := httptest.NewRequestWithContext(context.WithValue(wait, resolvedFeatureKey{}, actor),
			http.MethodPost, localDebugSessionsPath+"/session/command", strings.NewReader(string(body)))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		localDebugHTTP{controller: c}.ServeHTTP(response, request)
		return response
	}
	if response := post(ctx, foreign, action, &thread); response.Code != http.StatusNotFound {
		t.Fatalf("foreign owner: %d %s", response.Code, response.Body)
	}
	for _, invalid := range []int64{0, 99} {
		response := post(ctx, owner, action, &invalid)
		if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "requires a thread from the current stop") {
			t.Fatalf("invalid thread %d: %d %s", invalid, response.Code, response.Body)
		}
	}
	peerDone, noticesDone := make(chan error, 1), make(chan error, 1)
	go func() { peerDone <- peer.Serve(ctx) }()
	go func() { noticesDone <- s.serveNotices(peer) }()
	accept := make(chan struct{})
	resumeSeen := make(chan struct{})
	next := make(chan struct{})
	adapterDone := make(chan error, 1)
	go func() { adapterDone <- scriptLocalResume(ctx, adapter, command, resumeSeen, accept, next) }()

	if command != "continue" {
		values, err := c.Variables(ctx, owner, "session", 51)
		if err != nil || len(values) != 1 || values[0].Value != "40" {
			t.Fatalf("initial value: %v, %v", values, err)
		}
	}
	refusal := post(ctx, owner, action, nil)
	var refusedProblem core.Problem
	if refusal.Code != http.StatusBadRequest || json.Unmarshal(refusal.Body.Bytes(), &refusedProblem) != nil ||
		refusedProblem.Code != "invalid" || refusedProblem.Message != "invalid: still paused" {
		t.Fatalf("expected correlated adapter refusal: %d %s", refusal.Code, refusal.Body)
	}
	refused, err := c.Snapshot(owner, "session")
	if err != nil || refused.State != "paused" || refused.Revision != 2 || refused.StopSeq != 1 ||
		refused.ActiveThread == nil || *refused.ActiveThread != thread ||
		refused.ActiveFrame == nil || *refused.ActiveFrame != frame || len(refused.StackFrames) != 1 ||
		len(refused.Scopes) != 1 || stopCtx.Err() != nil {
		t.Fatalf("refusal changed the old stop: %+v, %v", refused, err)
	}

	wait, cancelWait := context.WithCancel(ctx)
	defer cancelWait()
	requestDone := make(chan *httptest.ResponseRecorder, 1)
	explicitThread := int64(12)
	go func() {
		requestDone <- post(wait, owner, action, &explicitThread)
	}()
	select {
	case <-resumeSeen:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	other := "step_over"
	if action == "step_over" || action == "step_out" {
		other = "step_into"
	} else if action == "step_into" {
		other = "step_out"
	}
	if response := post(ctx, owner, other, &thread); response.Code != http.StatusConflict {
		t.Fatalf("second resume before reply: %d %s", response.Code, response.Body)
	}
	var beforeGrant localDebugSnapshot
	if command != "continue" {
		// The output follows the duplicate reply and continued notice while
		// the current request's acknowledgment is withheld.
		beforeGrant, err = c.NextSnapshot(ctx, owner, "session", refused.Revision)
		if err != nil || len(beforeGrant.Output) != 1 || beforeGrant.Output[0].Text != "before resume acknowledgment" {
			t.Fatalf("did not observe Delve's pre-response event sequence: %+v, %v", beforeGrant, err)
		}
	} else {
		beforeGrant, err = c.Snapshot(owner, "session")
	}
	if err != nil || beforeGrant.State != "paused" || beforeGrant.StateVersion != refused.StateVersion ||
		beforeGrant.ActiveFrame == nil || *beforeGrant.ActiveFrame != frame || stopCtx.Err() != nil {
		t.Fatalf("pending resume invalidated the stop: %+v, %v", beforeGrant, err)
	}
	if cancelWaitBeforeAck {
		cancelWait()
		select {
		case response := <-requestDone:
			if response.Code != http.StatusInternalServerError || !strings.Contains(response.Body.String(), "context canceled") {
				t.Fatalf("waiter cancellation: %d %s", response.Code, response.Body)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	close(accept)
	if !cancelWaitBeforeAck {
		select {
		case response := <-requestDone:
			var result struct {
				Session localDebugSnapshot `json:"session"`
			}
			if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &result) != nil ||
				result.Session.State != "running" || result.Session.StopSeq != 1 || result.Session.ActiveFrame != nil {
				t.Fatalf("step acknowledgment response: %d %s", response.Code, response.Body)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	running, err := c.NextSnapshot(ctx, owner, "session", beforeGrant.Revision)
	if err != nil || running.State != "running" || running.StopSeq != 1 || running.PausedLine != nil ||
		running.ActiveFrame != nil || len(running.StackFrames) != 0 || len(running.Scopes) != 0 ||
		!errors.Is(stopCtx.Err(), context.Canceled) {
		t.Fatalf("accepted resume did not retire the old generation: %+v, %v", running, err)
	}
	close(next)
	newPause := running
	for newPause.StopSeq != 2 || len(newPause.Scopes) == 0 {
		newPause, err = c.NextSnapshot(ctx, owner, "session", newPause.Revision)
		if err != nil {
			t.Fatal(err)
		}
	}
	if newPause.State != "paused" || newPause.PausedLine == nil || *newPause.PausedLine != 5 ||
		newPause.ActiveThread == nil || *newPause.ActiveThread != explicitThread ||
		newPause.ActiveFrame == nil || *newPause.ActiveFrame <= frame || len(newPause.StackFrames) != 1 ||
		newPause.StackFrames[0].ID != *newPause.ActiveFrame || newPause.Scopes[0].VariablesReference != 82 {
		t.Fatalf("subsequent stopped generation was not preserved: %+v", newPause)
	}
	if _, err := c.Variables(ctx, owner, "session", 51); err == nil {
		t.Fatal("old stop's reference survived")
	}
	if command != "continue" {
		if newPause.StoppedReason == nil || *newPause.StoppedReason != "step" {
			t.Fatalf("expected the step stop reason: %+v", newPause)
		}
		values, err := c.Variables(ctx, owner, "session", 82)
		if err != nil || len(values) != 1 || values[0].Value != "42" {
			t.Fatalf("value after step: %v, %v", values, err)
		}
	}
	if err := <-adapterDone; err != nil {
		t.Fatal(err)
	}
	_ = adapter.Close()
	if err := <-peerDone; !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
	<-noticesDone
	s.tasks.Wait()
}

func scriptLocalResume(ctx context.Context, conn net.Conn, command string, seen chan<- struct{}, accept, next <-chan struct{}) error {
	in := bufio.NewReader(conn)
	take := func(command string) (idedap.Message, error) {
		data, err := lsp.ReadMessage(in)
		if err != nil {
			return idedap.Message{}, err
		}
		var m idedap.Message
		if json.Unmarshal(data, &m) != nil || m.Type != "request" || m.Command != command {
			return idedap.Message{}, fmt.Errorf("expected %s, got %s", command, data)
		}
		return m, nil
	}
	send := func(msg idedap.Message) error {
		b, err := json.Marshal(msg)
		if err != nil {
			return err
		}
		return lsp.WriteMessage(conn, b)
	}
	reply := func(msg idedap.Message, ok bool, detail, body string) error {
		return send(idedap.Message{Type: "response", RequestSeq: msg.Seq, Command: msg.Command,
			Success: &ok, Error: detail, Body: json.RawMessage(body)})
	}
	variable := func(reference int64, value string) error {
		msg, err := take("variables")
		if err != nil {
			return err
		}
		var args struct {
			Reference int64 `json:"variablesReference"`
		}
		if json.Unmarshal(msg.Arguments, &args) != nil || args.Reference != reference {
			return fmt.Errorf("wrong variable reference: %s", msg.Arguments)
		}
		return reply(msg, true, "", fmt.Sprintf(`{"variables":[{"name":"value","value":%q,"variablesReference":0}]}`, value))
	}
	if command != "continue" {
		if err := variable(51, "40"); err != nil {
			return err
		}
	}
	var denied idedap.Message
	for _, want := range []int64{7, 12} {
		resume, err := take(command)
		if err != nil {
			return err
		}
		var args map[string]int64
		if json.Unmarshal(resume.Arguments, &args) != nil || len(args) != 1 || args["threadId"] != want {
			return fmt.Errorf("wrong %s arguments: %s", command, resume.Arguments)
		}
		if want == 7 {
			denied = resume
			if err := reply(resume, false, "still paused", ""); err != nil {
				return err
			}
			continue
		}
		body := `{"allThreadsContinued":true}`
		if command != "continue" {
			body = ""
			if err := reply(denied, true, "", ""); err != nil {
				return err
			}
			if err := send(idedap.Message{Type: "event", Event: "continued", Body: json.RawMessage(`{"threadId":12,"allThreadsContinued":true}`)}); err != nil {
				return err
			}
			if err := send(idedap.Message{Type: "event", Event: "output", Body: json.RawMessage(`{"category":"console","output":"before resume acknowledgment"}`)}); err != nil {
				return err
			}
		}
		close(seen)
		select {
		case <-accept:
		case <-ctx.Done():
			return ctx.Err()
		}
		if err := reply(resume, true, "", body); err != nil {
			return err
		}
	}
	select {
	case <-next:
	case <-ctx.Done():
		return ctx.Err()
	}
	reason := "breakpoint"
	if command != "continue" {
		reason = "step"
	}
	body := json.RawMessage(fmt.Sprintf(`{"threadId":12,"reason":%q}`, reason))
	if err := send(idedap.Message{Type: "event", Event: "stopped", Body: body}); err != nil {
		return err
	}
	for _, step := range []struct{ command, body string }{
		{"threads", `{"threads":[{"id":12,"name":"goroutine 12"}]}`},
		{"stackTrace", `{"stackFrames":[{"id":14,"name":"main","line":5,"source":{"path":"/fixture/main.go"}}]}`},
		{"scopes", `{"scopes":[{"name":"Locals","variablesReference":82}]}`},
	} {
		msg, err := take(step.command)
		if err != nil {
			return err
		}
		if err := reply(msg, true, "", step.body); err != nil {
			return err
		}
	}
	if command != "continue" {
		return variable(82, "42")
	}
	return nil
}
