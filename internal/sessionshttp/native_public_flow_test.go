//go:build (darwin || linux) && cgo

package sessionshttp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"otto/internal/activityrepo"
	"otto/internal/agenttasksnudge"
	"otto/internal/auth"
	"otto/internal/meta"
	"otto/internal/sessionmodel"
	"otto/internal/sessiontranscripthttp"
	"otto/internal/transcript"
	"otto/internal/transcript/filecache"
	"otto/internal/transcript/history"
	"otto/internal/transcript/livetail"
	"otto/internal/workgraph"
	"otto/internal/workgraph/artifacts"
	"otto/internal/workspaces"
)

const publicNativeThread = "11111111-1111-4111-8111-111111111111"
const publicNativeTurn = "019a2a0a-0000-7000-8000-000000000001"

type publicNativeWire struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

// The child is this package's actual test executable over owned stdio. It is
// not an agent CLI, fake Manager or live provider/account/model acceptance.
func TestNativeHTTPPublicStdioPeer(t *testing.T) {
	if os.Getenv("OTTO_NATIVE_PUBLIC_PEER") != "1" {
		return
	}
	time.AfterFunc(20*time.Second, func() { os.Exit(74) })
	if e := runPublicNativePeer(); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(73)
	}
	os.Exit(0)
}
func runPublicNativePeer() error {
	reader := bufio.NewReader(os.Stdin)
	send := func(v any) error { return json.NewEncoder(os.Stdout).Encode(v) }
	read := func() (publicNativeWire, error) {
		var frame publicNativeWire
		line, e := reader.ReadBytes('\n')
		if e != nil {
			return frame, e
		}
		e = json.Unmarshal(line, &frame)
		return frame, e
	}
	frame, e := read()
	if e != nil {
		return e
	}
	if frame.Method != "initialize" {
		return errors.New("initialize must be first")
	}
	if e = send(map[string]any{"id": frame.ID, "result": map[string]any{"userAgent": "public-native-fixture"}}); e != nil {
		return e
	}
	frame, e = read()
	if e != nil {
		return e
	}
	if frame.Method != "initialized" || len(frame.ID) != 0 {
		return errors.New("initialized notification missing")
	}
	audit := os.Getenv("OTTO_NATIVE_PUBLIC_AUDIT")
	requests := []publicNativeWire{}
	for {
		frame, e = read()
		if errors.Is(e, io.EOF) {
			return nil
		}
		if e != nil {
			return e
		}
		requests = append(requests, frame)
		bytes, e := json.Marshal(requests)
		if e != nil {
			return e
		}
		if e = os.WriteFile(audit, bytes, 0600); e != nil {
			return e
		}
		switch frame.Method {
		case "thread/start":
			cwd, _ := os.Getwd()
			reply := map[string]any{"approvalPolicy": "untrusted", "approvalsReviewer": "user", "cwd": cwd, "model": "fixture-model", "modelProvider": "openai", "sandbox": map[string]any{"type": "readOnly", "networkAccess": false}, "thread": map[string]any{"id": publicNativeThread, "cliVersion": "0.165.0", "createdAt": int64(1793188800), "updatedAt": int64(1793188800), "cwd": cwd, "ephemeral": false, "modelProvider": "openai", "preview": "", "projectId": nil, "sessionId": publicNativeThread, "source": "appServer", "status": map[string]any{"type": "idle"}, "turns": []any{}}}
			if e = send(map[string]any{"id": frame.ID, "result": reply}); e != nil {
				return e
			}
		case "turn/start":
			var p struct {
				ThreadID string `json:"threadId"`
				Input    []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"input"`
			}
			if e = json.Unmarshal(frame.Params, &p); e != nil {
				return e
			}
			if p.ThreadID != publicNativeThread || len(p.Input) != 1 || p.Input[0].Type != "text" || p.Input[0].Text != "shared native prompt" {
				return errors.New("HTTP did not preserve typed native turn input")
			}
			turn := map[string]any{"id": publicNativeTurn, "status": "inProgress", "items": []any{}}
			if e = send(map[string]any{"method": "turn/started", "params": map[string]any{"threadId": publicNativeThread, "turn": turn}}); e != nil {
				return e
			}
			if e = send(map[string]any{"id": frame.ID, "result": map[string]any{"turn": turn}}); e != nil {
				return e
			}
		case "turn/interrupt":
			var p struct {
				ThreadID string `json:"threadId"`
				TurnID   string `json:"turnId"`
			}
			if e = json.Unmarshal(frame.Params, &p); e != nil {
				return e
			}
			if p.ThreadID != publicNativeThread || p.TurnID != publicNativeTurn {
				return errors.New("HTTP interrupt changed captured native identity")
			}
			if e = send(map[string]any{"id": frame.ID, "result": map[string]any{}}); e != nil {
				return e
			}
			for {
				if _, e = os.Stat(audit + ".complete"); e == nil {
					break
				}
				time.Sleep(time.Millisecond)
			}
			for _, item := range []any{map[string]any{"id": "public-user", "type": "userMessage", "content": []any{map[string]any{"type": "text", "text": "shared native prompt", "text_elements": []any{}}}}, map[string]any{"id": "public-answer", "type": "agentMessage", "text": "persisted native HTTP output"}} {
				if e = send(map[string]any{"method": "item/completed", "params": map[string]any{"threadId": publicNativeThread, "turnId": publicNativeTurn, "completedAtMs": int64(1793188800000), "item": item}}); e != nil {
					return e
				}
			}
			if e = send(map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": publicNativeThread, "turn": map[string]any{"id": publicNativeTurn, "status": "interrupted", "items": []any{}}}}); e != nil {
				return e
			}
		default:
			return fmt.Errorf("unexpected automatic/native RPC %q", frame.Method)
		}
	}
}
func publicShellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
func publicNativeRegistry(t *testing.T, f *fixture) string {
	t.Helper()
	dir := t.TempDir()
	program, audit := filepath.Join(dir, "codex-native-public-peer"), filepath.Join(dir, "wire.json")
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	script := "#!/bin/sh\nexport OTTO_NATIVE_PUBLIC_PEER=1\nexport OTTO_NATIVE_PUBLIC_AUDIT=" + publicShellQuote(audit) + "\nexec " + publicShellQuote(exe) + " '-test.run=^TestNativeHTTPPublicStdioPeer$'\n"
	if e = os.WriteFile(program, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	f.registry.Reload(map[string]meta.ProviderOverride{"codex": {Cmd: program, Args: []string{}}})
	return audit
}
func publicHistoryHandler(t *testing.T, f *fixture) http.Handler {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	dir := t.TempDir()
	opts := f.handler.(*handler).o
	cache := filecache.New(ctx)
	t.Cleanup(cache.Close)
	graph := workgraph.New(workgraph.NewRepo(f.store), opts.Events)
	mirror, e := artifacts.New(ctx, graph)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(mirror.Close)
	live, e := livetail.New(livetail.Options{Mirror: mirror, Shutdown: ctx, Manager: f.manager, Events: opts.Events, DataDir: dir})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(live.Close)
	index, e := history.NewIndexer(ctx, history.NewIndexRepo(f.store), opts.Events, history.RootConfig{Env: transcript.RootsEnv{Isolated: true}, Home: dir, DataDir: dir})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(index.Close)
	activity := activityrepo.New(f.store)
	nudger, e := agenttasksnudge.New(ctx, f.manager, activity, opts.Events)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(nudger.Close)
	h, e := sessiontranscripthttp.New(sessiontranscripthttp.Options{Mirror: mirror, Activity: activity, Nudge: nudger, Events: opts.Events, Index: index, Live: live, Manager: f.manager, Sessions: f.repo, DataDir: dir, Home: dir, Roots: transcript.RootsEnv{Isolated: true}, Cache: cache, Resolve: opts.Resolve, Policy: sessiontranscripthttp.NewPolicy(f.store, func(*http.Request, auth.Context, string) error { return nil })})
	if e != nil {
		t.Fatal(e)
	}
	return h
}
func publicControl(t *testing.T, f *fixture, id string) map[string]any {
	t.Helper()
	w := f.call(t, "owner", "GET", "/api/v1/sessions/"+id+"/control", "")
	expect(t, w, 200)
	var v map[string]any
	if e := json.Unmarshal(w.Body.Bytes(), &v); e != nil {
		t.Fatal(e)
	}
	return v
}
func TestNativeHTTPPublicCreateAttachShareSendAgentStopAndPersistedHistory(t *testing.T) {
	f := setup(t)
	audit := publicNativeRegistry(t, f)
	w := f.call(t, "owner", "POST", "/api/v1/workspaces/"+f.ws.ID+"/sessions", `{"kind":"agent","provider":"codex","meta":{"agent_transport":"codex_app_server"}}`)
	expect(t, w, 200)
	var row sessionmodel.Session
	if e := json.Unmarshal(w.Body.Bytes(), &row); e != nil {
		t.Fatal(e)
	}
	if row.ID == "" || row.ProviderSessionID != nil || !f.manager.IsLive(row.ID) || f.manager.LiveHandle(row.ID) != nil {
		t.Fatal("public native creation bypassed bootstrap/same-session transport", w.Body.String())
	}
	ctl := publicControl(t, f, row.ID)
	epoch, ok := ctl["epoch"].(string)
	if !ok || epoch == "0" {
		t.Fatal("native epoch is not durable decimal string", ctl)
	}
	prefix := "/api/v1/sessions/" + row.ID
	body := `{"epoch":"` + epoch + `"}`
	expect(t, f.call(t, "owner", "POST", prefix+"/control/attach", body), 200)
	ctl = publicControl(t, f, row.ID)
	if ctl["thread_id"] != publicNativeThread || ctl["state"] != "idle" {
		t.Fatal("attach did not commit actual native thread", ctl)
	}
	turn := `{"epoch":"` + epoch + `","text":"shared native prompt"}`
	number, err := strconv.ParseUint(epoch, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	stale := `{"epoch":"` + strconv.FormatUint(number+1, 10) + `","text":"shared native prompt"}`
	expect(t, f.call(t, "owner", "POST", prefix+"/control/turn", stale), 409)
	expect(t, f.call(t, "owner", "POST", prefix+"/control/turn", turn, "X-Fixture-Share", row.ID, "X-Fixture-Role", "editor"), 200)
	expect(t, f.call(t, "owner", "POST", prefix+"/control/turn", turn), 409)
	ctl = publicControl(t, f, row.ID)
	if ctl["active_turn_id"] != publicNativeTurn || ctl["state"] != "working" {
		t.Fatal("turn ACK lost actual native turn", ctl)
	}
	stop := `{"epoch":"` + epoch + `","expected_turn_id":"` + publicNativeTurn + `"}`
	expect(t, f.call(t, "owner", "POST", prefix+"/control/interrupt", `{"epoch":"`+epoch+`","expected_turn_id":"stale-turn"}`), 409)
	workspacesRepo := workspaces.New(f.store)
	if err := workspacesRepo.SetMember(context.Background(), f.ws.ID, f.users["owner"].ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}
	expect(t, f.call(t, "owner", "POST", prefix+"/control/interrupt", stop), 403)
	if err := workspacesRepo.SetMember(context.Background(), f.ws.ID, f.users["owner"].ID, workspaces.Admin); err != nil {
		t.Fatal(err)
	}
	w = f.call(t, "owner", "POST", prefix+"/control/interrupt", stop, "X-Fixture-Agent", row.ID)
	expect(t, w, 200)
	if w.Body.String() != `{"requested":true}` {
		t.Fatal("interrupt is request ACK, not synthetic completion", w.Body.String())
	}
	ctl = publicControl(t, f, row.ID)
	if ctl["state"] == "idle" || ctl["active_turn_id"] != publicNativeTurn {
		t.Fatal("interrupt ACK fabricated turn completion", ctl)
	}
	if e := os.WriteFile(audit+".complete", nil, 0600); e != nil {
		t.Fatal(e)
	}
	historyHandler := publicHistoryHandler(t, f)
	deadline := time.Now().Add(5 * time.Second)
	found := false
	for time.Now().Before(deadline) {
		r := httptest.NewRequest("GET", prefix+"/transcript", nil)
		r.Header.Set("X-Fixture-User", "owner")
		out := httptest.NewRecorder()
		historyHandler.ServeHTTP(out, r)
		if out.Code == 200 && strings.Contains(out.Body.String(), "persisted native HTTP output") {
			found = true
			break
		}
		time.Sleep(time.Millisecond)
	}
	if !found {
		t.Fatal("public authorized native transcript did not display actual persisted peer output")
	}
	expect(t, f.call(t, "owner", "POST", prefix+"/kill", ""), 200)
	r := httptest.NewRequest("GET", prefix+"/transcript", nil)
	r.Header.Set("X-Fixture-User", "owner")
	out := httptest.NewRecorder()
	historyHandler.ServeHTTP(out, r)
	if out.Code != 200 || !strings.Contains(out.Body.String(), "persisted native HTTP output") || f.manager.IsLive(row.ID) {
		t.Fatal("history was lost or resumed provider after owned stop", out.Code, out.Body.String())
	}
	var requests []publicNativeWire
	bytes, e := os.ReadFile(audit)
	if e != nil || json.Unmarshal(bytes, &requests) != nil {
		t.Fatal("actual stdio audit unavailable", e)
	}
	if len(requests) != 3 || requests[0].Method != "thread/start" || requests[1].Method != "turn/start" || requests[2].Method != "turn/interrupt" {
		t.Fatalf("native route secretly replayed/proxied input: %+v", requests)
	}
}
