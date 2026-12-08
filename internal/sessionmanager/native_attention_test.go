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
	"testing"
	"time"

	"otto/internal/events"
	"otto/internal/pty"
	"otto/internal/sessionmodel"
	"otto/internal/workspaces"
)

// A new independently owned real stdio peer. Original frozen peers stay intact.
func TestNativeAttentionStdioPeer(t *testing.T) {
	if os.Getenv("OTTO_NATIVE_ATTENTION_HELPER") != "1" {
		return
	}
	time.AfterFunc(20*time.Second, func() { os.Exit(74) })
	if e := runNativeAttentionStdioPeer(); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(73)
	}
	os.Exit(0)
}
func runNativeAttentionStdioPeer() error {
	path := os.Getenv("OTTO_NATIVE_THREAD_AUDIT")
	audit := nativeThreadAudit{PID: os.Getpid(), Requests: []nativeManagerWire{}}
	persist := func() error {
		b, e := json.Marshal(audit)
		if e != nil {
			return e
		}
		if e = os.WriteFile(path+".tmp", b, 0600); e != nil {
			return e
		}
		return os.Rename(path+".tmp", path)
	}
	if e := persist(); e != nil {
		return e
	}
	r := bufio.NewReader(os.Stdin)
	read := func() (nativeManagerWire, error) {
		line, e := r.ReadBytes('\n')
		if e != nil {
			return nativeManagerWire{}, e
		}
		var m nativeManagerWire
		e = json.Unmarshal(line, &m)
		return m, e
	}
	send := func(v any) error { return json.NewEncoder(os.Stdout).Encode(v) }
	first, e := read()
	if e != nil {
		return e
	}
	if first.Method != "initialize" {
		return errors.New("native attention peer expected real initialize")
	}
	if e = send(map[string]any{"id": first.ID, "result": map[string]any{"userAgent": "native-attention-peer"}}); e != nil {
		return e
	}
	second, e := read()
	if e != nil {
		return e
	}
	if second.Method != "initialized" {
		return errors.New("native attention peer expected initialized")
	}
	audit.Initialized = true
	if e = persist(); e != nil {
		return e
	}
	terminal := func() error {
		return send(map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": nativeThreadFixtureID, "turn": nativeTurnFixture("completed")}})
	}
	for {
		m, e := read()
		if errors.Is(e, io.EOF) {
			return nil
		}
		if e != nil {
			return e
		}
		audit.Requests = append(audit.Requests, m)
		if e = persist(); e != nil {
			return e
		}
		switch m.Method {
		case "thread/start", "thread/resume":
			response := nativeThreadFixtureResponse(nativeThreadFixtureID)
			if m.Method == "thread/resume" {
				response["thread"].(map[string]any)["turns"] = []any{nativeTurnFixture("completed")}
			}
			if e = send(map[string]any{"id": m.ID, "result": response}); e != nil {
				return e
			}
			if m.Method == "thread/resume" {
				if e = terminal(); e != nil {
					return e
				}
			}
		case "turn/start":
			var params struct {
				Input []struct {
					Text string `json:"text"`
				} `json:"input"`
			}
			if json.Unmarshal(m.Params, &params) != nil || len(params.Input) != 1 {
				return errors.New("invalid typed native attention input")
			}
			if e = send(map[string]any{"method": "turn/started", "params": map[string]any{"threadId": nativeThreadFixtureID, "turn": nativeTurnFixture("inProgress")}}); e != nil {
				return e
			}
			if e = sendNativeTurnCompletion(send, params.Input[0].Text); e != nil {
				return e
			}
			if e = terminal(); e != nil {
				return e
			}
			// Both real terminal notifications precede the original start reply.
			if e = send(map[string]any{"id": m.ID, "result": map[string]any{"turn": nativeTurnFixture("inProgress")}}); e != nil {
				return e
			}
		case "config/read":
			if e = terminal(); e != nil {
				return e
			}
			// A valid late finalized item makes a DB cursor barrier after the replay.
			// A generic projection revision is still not a new turn/needs-you signal.
			if e = send(map[string]any{"method": "item/completed", "params": map[string]any{"threadId": nativeThreadFixtureID, "turnId": nativeTurnFixtureID, "completedAtMs": int64(1793188800010), "item": map[string]any{"id": "native-attention-barrier", "type": "agentMessage", "text": "metadata projection barrier"}}}); e != nil {
				return e
			}
			if e = send(map[string]any{"id": m.ID, "result": map[string]any{"config": map[string]any{}}}); e != nil {
				return e
			}
		default:
			return fmt.Errorf("unexpected native attention method %s", m.Method)
		}
	}
}
func nativeAttentionCommand(t *testing.T, ws workspaces.Workspace) (pty.CommandSpec, string) {
	t.Helper()
	dir := t.TempDir()
	wrapper := filepath.Join(dir, "attention peer")
	path := filepath.Join(dir, "audit.json")
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(wrapper, []byte("#!/bin/sh\nexec \"$OTTO_NATIVE_ATTENTION_EXE\" '-test.run=^TestNativeAttentionStdioPeer$'\n"), 0700); e != nil {
		t.Fatal(e)
	}
	return pty.CommandSpec{Program: wrapper, Args: []string{"app-server", "--listen", "stdio://"}, CWD: &ws.RootPath, Env: [][2]string{{"OTTO_NATIVE_ATTENTION_HELPER", "1"}, {"OTTO_NATIVE_ATTENTION_EXE", exe}, {"OTTO_NATIVE_THREAD_AUDIT", path}}}, path
}
func nativeAttentionDrain(t *testing.T, sub *events.Subscription, id string, all *[]events.SessionAttention) {
	t.Helper()
	for {
		event, e := sub.TryRecv()
		if errors.Is(e, events.ErrEmpty) {
			return
		}
		if e != nil {
			t.Fatal(e)
		}
		if a, ok := event.(events.SessionAttention); ok && a.SessionID == id {
			*all = append(*all, a)
		}
	}
}
func nativeAttentionOriginalTuple(t *testing.T, m *Manager, id string, event events.SessionAttention) {
	t.Helper()
	b, e := json.Marshal(event)
	if e != nil {
		t.Fatal(e)
	}
	var wire map[string]json.RawMessage
	if e = json.Unmarshal(b, &wire); e != nil {
		t.Fatal(e)
	}
	var notice, epochText, revisionText string
	if json.Unmarshal(wire["notice_id"], &notice) != nil || notice == "" || json.Unmarshal(wire["epoch"], &epochText) != nil || json.Unmarshal(wire["revision"], &revisionText) != nil {
		t.Fatalf("native attention lacks immutable opaque identity/original decimal tuple: %s", b)
	}
	epoch, e := strconv.ParseUint(epochText, 10, 64)
	if e != nil || epoch == 0 {
		t.Fatal("invalid native notice epoch", epochText, e)
	}
	revision, e := strconv.ParseUint(revisionText, 10, 64)
	if e != nil || revision == 0 {
		t.Fatal("invalid native notice revision", revisionText, e)
	}
	var storedEpoch, storedRevision uint64
	if e = m.repo.Pool().Reader.QueryRowContext(context.Background(), "SELECT epoch,revision FROM session_native_notices WHERE session_id=? AND notice_id=?", id, notice).Scan(&storedEpoch, &storedRevision); e != nil || storedEpoch != epoch || storedRevision != revision {
		t.Fatal("native notice original tuple was not durably journaled", storedEpoch, storedRevision, e)
	}
	current, e := m.repo.NativeState(context.Background(), id)
	if e != nil || current.Revision <= revision {
		t.Fatal("native replay barrier failed to advance independently of original notice tuple", current, e)
	}
}
func nativeAttentionBarrier(t *testing.T, m *Manager, id string) {
	t.Helper()
	view, e := m.NativeTranscript(context.Background(), id)
	if e != nil {
		t.Fatal(e)
	}
	before := view.Cursor
	a, e := m.nativeAdmission(context.Background(), id, "owner", false, nativeThreadEpoch(t, m, id), func(context.Context) error { return nil }, nil)
	if e != nil {
		t.Fatal(e)
	}
	if e = a.client.Call(context.Background(), "config/read", map[string]any{"includeLayers": false}, nil); e != nil {
		t.Fatal(e)
	}
	eventually(t, "actual native duplicate/projection barrier was not reduced", func() bool {
		v, e := m.NativeTranscript(context.Background(), id)
		return e == nil && v.Cursor != before
	})
}

func TestManagerNativeAttentionActualCompletionOnceAndNoIdleReplay(t *testing.T) {
	m, _, sub, ws := fixture(t)
	m.options.Isolated = true
	spec, _ := nativeAttentionCommand(t, ws)
	row := createNativeManagerRow(t, m, ws, spec, `{"agent_transport":"codex_app_server"}`)
	_ = attachNativeThread(t, m, row.ID)
	api := requireNativeTurnController(t, m)
	if _, e := api.HumanStartNativeTurnChecked(context.Background(), row.ID, "owner", false, nativeThreadEpoch(t, m, row.ID), "native attention work", func(context.Context) error { return nil }); e != nil {
		t.Fatal(e)
	}
	var notices []events.SessionAttention
	eventually(t, "actual native turn/completed never produced existing session_attention", func() bool { nativeAttentionDrain(t, sub, row.ID, &notices); return len(notices) > 0 })
	nativeAttentionBarrier(t, m, row.ID)
	for i := 0; i < 4; i++ {
		if _, e := m.NativeControl(context.Background(), row.ID); e != nil {
			t.Fatal(e)
		}
		if _, e := m.NativeTranscript(context.Background(), row.ID); e != nil {
			t.Fatal(e)
		}
	}
	nativeAttentionDrain(t, sub, row.ID, &notices)
	if len(notices) != 1 || notices[0].Reason != "turn_end" || notices[0].WorkspaceID != ws.ID {
		t.Fatalf("completion-before-ACK/duplicate/revision/snapshot raised duplicate or unscoped attention: %+v", notices)
	}
	nativeAttentionOriginalTuple(t, m, row.ID, notices[0])
}

func TestManagerNativeAttentionHydratedCompletedHistoryDoesNotResurrect(t *testing.T) {
	m, _, sub, ws := fixture(t)
	m.options.Isolated = true
	spec, path := nativeAttentionCommand(t, ws)
	m.providers.Reload(map[string]any{"codex": map[string]any{"cmd": spec.Program, "args": []string{}}})
	m.options.PreSpawnHook = PreSpawnHookFunc(func(context.Context, workspaces.Workspace, string, string, *SpawnContext) (Injection, error) {
		return Injection{Env: append([][2]string(nil), spec.Env...)}, nil
	})
	row := createNativeManagerRow(t, m, ws, spec, `{"agent_transport":"codex_app_server"}`)
	_ = attachNativeThread(t, m, row.ID)
	api := requireNativeTurnController(t, m)
	if _, e := api.HumanStartNativeTurnChecked(context.Background(), row.ID, "owner", false, nativeThreadEpoch(t, m, row.ID), "finished before resume", func(context.Context) error { return nil }); e != nil {
		t.Fatal(e)
	}
	var notices []events.SessionAttention
	eventually(t, "initial native attention missing", func() bool { nativeAttentionDrain(t, sub, row.ID, &notices); return len(notices) > 0 })
	nativeAttentionDrain(t, sub, row.ID, &notices)
	if len(notices) != 1 {
		t.Fatalf("initial completion was not deduplicated: %+v", notices)
	}
	old := nativeThreadLog(t, path)
	if e := m.Suspend(context.Background(), row.ID); e != nil {
		t.Fatal(e)
	}
	assertNativeManagerChildReaped(t, old.PID)
	if e := m.EnsureLive(context.Background(), row.ID); e != nil {
		t.Fatal(e)
	}
	nativeAttentionBarrier(t, m, row.ID)
	nativeAttentionDrain(t, sub, row.ID, &notices)
	if len(notices) != 1 {
		t.Fatalf("resume/history replay resurrected previously delivered attention: %+v", notices)
	}
}

func TestManagerNativeAttentionRetainsExistingHiddenSourceExclusion(t *testing.T) {
	m, repo, sub, ws := fixture(t)
	m.options.Isolated = true
	spec, _ := nativeAttentionCommand(t, ws)
	row := createNativeManagerRow(t, m, ws, spec, `{"agent_transport":"codex_app_server","source":"review"}`)
	_ = attachNativeThread(t, m, row.ID)
	api := requireNativeTurnController(t, m)
	if _, e := api.HumanStartNativeTurnChecked(context.Background(), row.ID, "owner", false, nativeThreadEpoch(t, m, row.ID), "hidden review work", func(context.Context) error { return nil }); e != nil {
		t.Fatal(e)
	}
	eventually(t, "hidden native work did not finish", func() bool {
		r, e := repo.Get(context.Background(), row.ID)
		return e == nil && r.Status == sessionmodel.Idle
	})
	nativeAttentionBarrier(t, m, row.ID)
	var notices []events.SessionAttention
	nativeAttentionDrain(t, sub, row.ID, &notices)
	if len(notices) != 0 {
		t.Fatalf("native transport bypassed existing hidden automation source policy: %+v", notices)
	}
}
