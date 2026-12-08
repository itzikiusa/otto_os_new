//go:build (darwin || linux) && cgo

package sessionmanager

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"otto/internal/events"
	"otto/internal/pty"
	"otto/internal/sessionmodel"
	"otto/internal/workspaces"
)

// A real independently owned stdio peer, with controlled native item/request
// events. No output body or human answer is recorded in its audit.
func TestNativeControlProducerPeer(t *testing.T) {
	if os.Getenv("OTTO_NATIVE_CONTROL_PEER") != "1" {
		return
	}
	time.AfterFunc(20*time.Second, func() { os.Exit(74) })
	if e := runNativeControlProducerPeer(); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(73)
	}
	os.Exit(0)
}
func runNativeControlProducerPeer() error {
	r := bufio.NewReader(os.Stdin)
	read := func() (map[string]json.RawMessage, error) {
		line, e := r.ReadBytes('\n')
		if e != nil {
			return nil, e
		}
		var frame map[string]json.RawMessage
		e = json.Unmarshal(line, &frame)
		return frame, e
	}
	send := func(v any) error { return json.NewEncoder(os.Stdout).Encode(v) }
	first, e := read()
	if e != nil {
		return e
	}
	if e = send(map[string]any{"id": first["id"], "result": map[string]any{"userAgent": "codex_cli_rs/0.165.0", "codexHome": os.Getenv("CODEX_HOME"), "platformFamily": "unix", "platformOs": "macos"}}); e != nil {
		return e
	}
	second, e := read()
	if e != nil {
		return e
	}
	var secondMethod string
	_ = json.Unmarshal(second["method"], &secondMethod)
	if secondMethod != "initialized" {
		return errors.New("initialized missing")
	}
	mode := os.Getenv("OTTO_NATIVE_CONTROL_MODE")
	if e = os.WriteFile(os.Getenv("OTTO_NATIVE_CONTROL_READY"), []byte(fmt.Sprint(os.Getpid())), 0600); e != nil {
		return e
	}
	item := func(id, text, thread string, complete bool) error {
		method := "item/agentMessage/delta"
		params := map[string]any{"threadId": thread, "turnId": nativeTurnFixtureID, "itemId": id, "delta": text}
		if complete {
			method = "item/completed"
			params = map[string]any{"threadId": thread, "turnId": nativeTurnFixtureID, "item": map[string]any{"id": id, "type": "agentMessage", "text": text}, "completedAtMs": int64(1793188800010)}
		}
		return send(map[string]any{"method": method, "params": params})
	}
	for {
		frame, e := read()
		if errors.Is(e, io.EOF) {
			return nil
		}
		if e != nil {
			return e
		}
		var method string
		_ = json.Unmarshal(frame["method"], &method)
		if method == "" {
			if mode != "question" || string(frame["id"]) != "0" {
				return errors.New("unexpected native response identity")
			}
			// Physical response has arrived. Do not persist/echo its answer values.
			if e = os.WriteFile(os.Getenv("OTTO_NATIVE_CONTROL_ANSWERED"), []byte("response received"), 0600); e != nil {
				return e
			}
			for {
				if _, e = os.Stat(os.Getenv("OTTO_NATIVE_CONTROL_RESOLVE")); e == nil {
					break
				}
				time.Sleep(time.Millisecond)
			}
			if e = send(map[string]any{"method": "serverRequest/resolved", "params": map[string]any{"threadId": nativeThreadFixtureID, "requestId": 0}}); e != nil {
				return e
			}
			if e = send(map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": nativeThreadFixtureID, "turn": nativeTurnFixture("completed")}}); e != nil {
				return e
			}
			continue
		}
		switch method {
		case "thread/start", "thread/resume":
			if e = send(map[string]any{"id": frame["id"], "result": nativeThreadFixtureResponse(nativeThreadFixtureID)}); e != nil {
				return e
			}
		case "turn/start":
			if e = send(map[string]any{"method": "turn/started", "params": map[string]any{"threadId": nativeThreadFixtureID, "turn": nativeTurnFixture("inProgress")}}); e != nil {
				return e
			}
			if e = send(map[string]any{"id": frame["id"], "result": map[string]any{"turn": nativeTurnFixture("inProgress")}}); e != nil {
				return e
			}
			if mode == "question" {
				if e = send(map[string]any{"id": 0, "method": "item/tool/requestUserInput", "params": map[string]any{"threadId": nativeThreadFixtureID, "turnId": nativeTurnFixtureID, "itemId": "producer-question", "isBlocking": true, "questions": []any{map[string]any{"id": "fixture_choice", "header": "Choice", "question": "Choose a fixture value", "isOther": true, "isSecret": true, "options": []any{map[string]any{"label": "Alpha", "description": "Fixture Alpha"}}}}}}); e != nil {
					return e
				}
			}
		case "config/read":
			var params struct {
				Stage string `json:"stage"`
			}
			if json.Unmarshal(frame["params"], &params) != nil {
				return errors.New("invalid stage")
			}
			switch params.Stage {
			case "one":
				e = item("stream-item", "first-event-body", nativeThreadFixtureID, false)
			case "two":
				e = item("stream-item", "-continued", nativeThreadFixtureID, false)
			case "finish":
				e = item("stream-item", "first-event-body-continued", nativeThreadFixtureID, true)
			case "repeat":
				if e = item("stream-item", "first-event-body-continued", nativeThreadFixtureID, true); e == nil {
					e = item("barrier-repeat", "ordered repeated-item barrier", nativeThreadFixtureID, true)
				}
			case "foreign":
				if e = item("foreign-item", "foreign-must-not-project", "22222222-2222-4222-8222-222222222222", true); e == nil {
					e = item("barrier-foreign", "ordered foreign-item barrier", nativeThreadFixtureID, true)
				}
			default:
				e = item("barrier-"+params.Stage, "ordered setup barrier", nativeThreadFixtureID, true)
			}
			if e != nil {
				return e
			}
			if e = send(map[string]any{"id": frame["id"], "result": map[string]any{"config": map[string]any{}}}); e != nil {
				return e
			}
		default:
			return errors.New("unexpected control producer method")
		}
	}
}
func nativeControlProducerCommand(t *testing.T, ws workspaces.Workspace, mode string) (pty.CommandSpec, string) {
	t.Helper()
	dir := t.TempDir()
	wrapper := filepath.Join(dir, "producer peer")
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(wrapper, []byte("#!/bin/sh\nexec \"$OTTO_NATIVE_CONTROL_EXE\" '-test.run=^TestNativeControlProducerPeer$'\n"), 0700); e != nil {
		t.Fatal(e)
	}
	return pty.CommandSpec{Program: wrapper, Args: []string{"app-server", "--listen", "stdio://"}, CWD: &ws.RootPath, Env: [][2]string{{"OTTO_NATIVE_CONTROL_PEER", "1"}, {"OTTO_NATIVE_CONTROL_EXE", exe}, {"OTTO_NATIVE_CONTROL_MODE", mode}, {"OTTO_NATIVE_CONTROL_READY", filepath.Join(dir, "ready")}, {"OTTO_NATIVE_CONTROL_ANSWERED", filepath.Join(dir, "answered")}, {"OTTO_NATIVE_CONTROL_RESOLVE", filepath.Join(dir, "resolve")}}}, dir
}
func drainNativeControlChanges(t *testing.T, sub *events.Subscription, id string, all *[]events.SessionControlChanged) {
	t.Helper()
	for {
		event, e := sub.TryRecv()
		if errors.Is(e, events.ErrEmpty) {
			return
		}
		if e != nil {
			t.Fatal(e)
		}
		raw, e := json.Marshal(event)
		if e != nil {
			t.Fatal(e)
		}
		if strings.Contains(string(raw), "answer-control-canary") || strings.Contains(string(raw), "first-event-body") {
			t.Fatal("native event leaked item/answer body")
		}
		change, ok := event.(events.SessionControlChanged)
		if !ok || change.SessionID != id {
			continue
		}
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw, &fields) != nil || len(fields) != 5 {
			t.Fatal("native control invalidation is not IDs-only", string(raw))
		}
		for _, key := range []string{"type", "session_id", "workspace_id", "epoch", "revision"} {
			if fields[key] == nil {
				t.Fatal("control invalidation missing scoped ordering", key)
			}
		}
		if change.WorkspaceID != "ws" {
			t.Fatal("native control event lost workspace scope", change)
		}
		if _, e = strconv.ParseUint(change.Epoch, 10, 64); e != nil {
			t.Fatal(e)
		}
		if _, e = strconv.ParseUint(change.Revision, 10, 64); e != nil {
			t.Fatal(e)
		}
		*all = append(*all, change)
	}
}
func awaitNativeControlChange(t *testing.T, m *Manager, sub *events.Subscription, id string, all *[]events.SessionControlChanged, want NativeControlSnapshot) {
	t.Helper()
	eventually(t, "actual native committed revision never emitted session_control_changed", func() bool {
		drainNativeControlChanges(t, sub, id, all)
		for _, e := range *all {
			if e.Epoch == want.Epoch && e.Revision == want.Revision {
				return true
			}
		}
		return false
	})
	current, e := m.NativeControl(context.Background(), id)
	if e != nil {
		t.Fatal(e)
	}
	got, _ := strconv.ParseUint(current.Revision, 10, 64)
	expected, _ := strconv.ParseUint(want.Revision, 10, 64)
	if current.Epoch != want.Epoch || got < expected {
		t.Fatal("control event precedes durable state", current, want)
	}
}
func nativeControlStage(t *testing.T, m *Manager, id, stage string) NativeControlSnapshot {
	t.Helper()
	before, e := m.NativeTranscript(context.Background(), id)
	if e != nil {
		t.Fatal(e)
	}
	a, e := m.nativeAdmission(context.Background(), id, "owner", false, nativeThreadEpoch(t, m, id), func(context.Context) error { return nil }, nil)
	if e != nil {
		t.Fatal(e)
	}
	if e = a.client.Call(context.Background(), "config/read", map[string]any{"stage": stage}, nil); e != nil {
		t.Fatal(e)
	}
	eventually(t, "actual native stage was not persisted", func() bool {
		v, e := m.NativeTranscript(context.Background(), id)
		return e == nil && v.Cursor != before.Cursor
	})
	control, e := m.NativeControl(context.Background(), id)
	if e != nil {
		t.Fatal(e)
	}
	return control
}
func nativeControlProducerFixture(t *testing.T) (*Manager, *events.Subscription, sessionmodel.Session) {
	t.Helper()
	m, _, sub, ws := fixture(t)
	m.options.Isolated = true
	spec, _ := nativeControlProducerCommand(t, ws, "stream")
	row := createNativeManagerRow(t, m, ws, spec, `{"agent_transport":"codex_app_server"}`)
	_ = attachNativeThread(t, m, row.ID)
	if _, e := m.HumanStartNativeTurnChecked(context.Background(), row.ID, "owner", false, nativeThreadEpoch(t, m, row.ID), "run stream fixture", func(context.Context) error { return nil }); e != nil {
		t.Fatal(e)
	}
	_ = nativeControlStage(t, m, row.ID, "setup")
	return m, sub, row
}

func TestManagerNativeControlProducerRealItemsWhileWorkingIDsOnly(t *testing.T) {
	m, sub, row := nativeControlProducerFixture(t)
	attention := m.events.Subscribe()
	defer attention.Close()
	var changes []events.SessionControlChanged
	drainNativeControlChanges(t, sub, row.ID, &changes)
	changes = nil
	first := nativeControlStage(t, m, row.ID, "one")
	if first.State != "working" {
		t.Fatal("fixture did not keep same working status", first)
	}
	awaitNativeControlChange(t, m, sub, row.ID, &changes, first)
	second := nativeControlStage(t, m, row.ID, "two")
	if second.State != "working" {
		t.Fatal(second)
	}
	awaitNativeControlChange(t, m, sub, row.ID, &changes, second)
	if first.Revision == second.Revision {
		t.Fatal("actual item deltas did not advance durable revision")
	}
	for {
		event, e := attention.TryRecv()
		if errors.Is(e, events.ErrEmpty) {
			break
		}
		if e != nil {
			t.Fatal(e)
		}
		if notice, ok := event.(events.SessionAttention); ok && notice.SessionID == row.ID {
			t.Fatal("working item invalidation raised attention without terminal/request evidence", notice)
		}
	}
	counts := map[string]int{}
	for _, e := range changes {
		counts[e.Epoch+":"+e.Revision]++
	}
	for _, n := range counts {
		if n != 1 {
			t.Fatal("same durable native revision emitted duplicate invalidations", changes)
		}
	}
	view, e := m.NativeTranscript(context.Background(), row.ID)
	if e != nil {
		t.Fatal(e)
	}
	found := false
	for _, turn := range view.Turns {
		for _, block := range turn.Blocks {
			if block.MD == "first-event-body-continued" {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("real streamed item not available through authoritative transcript")
	}
}
func TestManagerNativeControlProducerReadsAndRepeatedForeignItemsStayHonest(t *testing.T) {
	m, sub, row := nativeControlProducerFixture(t)
	_ = nativeControlStage(t, m, row.ID, "one")
	_ = nativeControlStage(t, m, row.ID, "two")
	finished := nativeControlStage(t, m, row.ID, "finish")
	var changes []events.SessionControlChanged
	awaitNativeControlChange(t, m, sub, row.ID, &changes, finished)
	changes = nil
	for i := 0; i < 4; i++ {
		if _, e := m.NativeControl(context.Background(), row.ID); e != nil {
			t.Fatal(e)
		}
		if _, e := m.NativeTranscript(context.Background(), row.ID); e != nil {
			t.Fatal(e)
		}
	}
	drainNativeControlChanges(t, sub, row.ID, &changes)
	if len(changes) != 0 {
		t.Fatal("GET/snapshot refresh manufactured native invalidation", changes)
	}
	for _, stage := range []string{"repeat", "foreign"} {
		prior, e := m.NativeControl(context.Background(), row.ID)
		if e != nil {
			t.Fatal(e)
		}
		next := nativeControlStage(t, m, row.ID, stage)
		awaitNativeControlChange(t, m, sub, row.ID, &changes, next)
		priorN, _ := strconv.ParseUint(prior.Revision, 10, 64)
		nextN, _ := strconv.ParseUint(next.Revision, 10, 64)
		if nextN != priorN+1 {
			t.Fatal("unchanged or foreign item changed durable control", prior, next)
		}
		if len(changes) != 1 || changes[0].Revision != next.Revision {
			t.Fatal("ignored item emitted event instead of only actual ordered barrier", changes)
		}
		changes = nil
	}
}
func TestManagerNativeControlProducerActualQuestionSubmittedResolvedAndTerminal(t *testing.T) {
	m, _, sub, ws := fixture(t)
	m.options.Isolated = true
	spec, dir := nativeControlProducerCommand(t, ws, "question")
	qualifyNativeQuestionFixture(t, m, spec.Program, "0.165.0")
	row := createNativeManagerRow(t, m, ws, spec, `{"agent_transport":"codex_app_server","native_experimental_api":true}`)
	_ = attachNativeThread(t, m, row.ID)
	controller := requireNativeQuestionController(t, m)
	if _, e := controller.HumanStartNativeTurnWithModeChecked(nativeQuestionPerson(), row.ID, "owner", false, nativeThreadEpoch(t, m, row.ID), "question invalidation fixture", "plan", func(context.Context) error { return nil }); e != nil {
		t.Fatal(e)
	}
	var request nativeQuestionDTO
	eventually(t, "actual question not pending", func() bool {
		requests := nativeQuestionSnapshot(t, m, nativeQuestionPerson(), row.ID)
		if len(requests) == 1 {
			request = requests[0]
		}
		return len(requests) == 1
	})
	accepted, e := m.NativeControl(context.Background(), row.ID)
	if e != nil {
		t.Fatal(e)
	}
	var changes []events.SessionControlChanged
	awaitNativeControlChange(t, m, sub, row.ID, &changes, accepted)
	changes = nil
	if e = controller.HumanAnswerNativeQuestionsChecked(nativeQuestionPerson(), row.ID, "owner", false, nativeThreadEpoch(t, m, row.ID), request.ID, map[string][]string{"fixture_choice": {"answer-control-canary"}}, func(context.Context) error { return nil }); e != nil {
		t.Fatal(e)
	}
	pending := nativeQuestionSnapshot(t, m, nativeQuestionPerson(), row.ID)
	if len(pending) != 1 || pending[0].State != "submitted" {
		t.Fatal("physical answer fabricated native resolution", pending)
	}
	submitted, e := m.NativeControl(context.Background(), row.ID)
	if e != nil {
		t.Fatal(e)
	}
	awaitNativeControlChange(t, m, sub, row.ID, &changes, submitted)
	changes = nil
	if e = os.WriteFile(filepath.Join(dir, "resolve"), []byte("release actual native resolution"), 0600); e != nil {
		t.Fatal(e)
	}
	eventually(t, "actual typed resolution/terminal did not finish", func() bool {
		control, e := m.NativeControl(context.Background(), row.ID)
		return e == nil && control.State == "idle" && len(nativeQuestionSnapshot(t, m, nativeQuestionPerson(), row.ID)) == 0
	})
	terminal, e := m.NativeControl(context.Background(), row.ID)
	if e != nil {
		t.Fatal(e)
	}
	awaitNativeControlChange(t, m, sub, row.ID, &changes, terminal)
	base, _ := strconv.ParseUint(submitted.Revision, 10, 64)
	seenResolve := false
	for _, change := range changes {
		rev, _ := strconv.ParseUint(change.Revision, 10, 64)
		if change.Epoch == submitted.Epoch && rev == base+1 {
			seenResolve = true
		}
	}
	if !seenResolve {
		t.Fatal("actual typed request resolution did not invalidate separately before terminal", changes)
	}
}
