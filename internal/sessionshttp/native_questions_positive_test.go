//go:build (darwin || linux) && cgo

package sessionshttp

import (
	"bufio"
	"bytes"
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

	"otto/internal/auth"
	"otto/internal/meta"
	"otto/internal/pty"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/workspaces"
)

const httpQuestionThread = "11111111-1111-4111-8111-111111111111"
const httpQuestionTurn = "019a2a0a-0000-7000-8000-000000000001"
const httpQuestionSecret = "private-native-http-answer-canary-20261029"

type httpQuestionWire struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}
type httpQuestionAudit struct {
	PID          int               `json:"pid"`
	Initialized  bool              `json:"initialized"`
	Experimental bool              `json:"experimental"`
	Methods      []string          `json:"methods"`
	ResponseIDs  []json.RawMessage `json:"response_ids"`
}

func httpQuestionTurnReply(status string) any {
	return map[string]any{"id": httpQuestionTurn, "status": status, "items": []any{}}
}
func httpQuestionThreadReply(id string) any {
	cwd, _ := os.Getwd()
	return map[string]any{"approvalPolicy": "untrusted", "approvalsReviewer": "user", "cwd": cwd, "model": "fixture-model", "modelProvider": "openai", "sandbox": map[string]any{"type": "readOnly", "networkAccess": false}, "thread": map[string]any{"id": id, "cliVersion": "0.165.0", "createdAt": int64(1793188800), "updatedAt": int64(1793188800), "cwd": cwd, "ephemeral": false, "modelProvider": "openai", "preview": "", "projectId": nil, "sessionId": id, "source": "appServer", "status": map[string]any{"type": "idle"}, "turns": []any{}}}
}

// Actual owned test executable over stdio; never an installed agent/account.
func TestNativeHTTPQuestionStdioPeer(t *testing.T) {
	if os.Getenv("OTTO_NATIVE_QUESTION_MANAGER_HELPER") != "http" {
		return
	}
	time.AfterFunc(20*time.Second, func() { os.Exit(74) })
	if e := runNativeHTTPQuestionPeer(); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(73)
	}
	os.Exit(0)
}
func runNativeHTTPQuestionPeer() error {
	path, mode := os.Getenv("OTTO_NATIVE_QUESTION_AUDIT"), os.Getenv("OTTO_NATIVE_QUESTION_MODE")
	a := httpQuestionAudit{PID: os.Getpid(), Methods: []string{}, ResponseIDs: []json.RawMessage{}}
	persist := func() error {
		b, e := json.Marshal(a)
		if e != nil {
			return e
		}
		if e = os.WriteFile(path+".tmp", b, 0600); e != nil {
			return e
		}
		return os.Rename(path+".tmp", path)
	}
	read := func(r *bufio.Reader) (httpQuestionWire, error) {
		line, e := r.ReadBytes('\n')
		if e != nil {
			return httpQuestionWire{}, e
		}
		var m httpQuestionWire
		e = json.Unmarshal(line, &m)
		return m, e
	}
	reader := bufio.NewReader(os.Stdin)
	send := func(v any) error { return json.NewEncoder(os.Stdout).Encode(v) }
	first, e := read(reader)
	if e != nil {
		return e
	}
	var init struct {
		Capabilities *struct {
			Experimental bool `json:"experimentalApi"`
		} `json:"capabilities"`
	}
	if first.Method != "initialize" || json.Unmarshal(first.Params, &init) != nil {
		return errors.New("bad initialize")
	}
	a.Experimental = init.Capabilities != nil && init.Capabilities.Experimental
	if e = send(map[string]any{"id": first.ID, "result": map[string]any{"userAgent": "codex_cli_rs/0.165.0", "codexHome": os.Getenv("CODEX_HOME"), "platformFamily": "unix", "platformOs": "macos"}}); e != nil {
		return e
	}
	second, e := read(reader)
	if e != nil {
		return e
	}
	if second.Method != "initialized" {
		return errors.New("initialized missing")
	}
	a.Initialized = true
	if e = persist(); e != nil {
		return e
	}
	rawID := json.RawMessage(`0`)
	if mode == "string" {
		rawID = json.RawMessage(`"0"`)
	}
	for {
		// httpQuestionWire deliberately has no result field. Read a separate local
		// wire only for responses and never include it in the on-disk audit.
		line, e := reader.ReadBytes('\n')
		if errors.Is(e, io.EOF) {
			return nil
		}
		if e != nil {
			return e
		}
		var wire struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
			Result json.RawMessage `json:"result"`
		}
		if json.Unmarshal(line, &wire) != nil {
			return errors.New("malformed incoming fixture frame")
		}
		if wire.Method == "" {
			if !bytes.Equal(bytes.TrimSpace(wire.ID), rawID) {
				return errors.New("response changed raw numeric/string request ID")
			}
			var result struct {
				Answers map[string]struct {
					Answers []string `json:"answers"`
				} `json:"answers"`
			}
			if json.Unmarshal(wire.Result, &result) != nil || len(result.Answers) != 1 || len(result.Answers["fixture_choice"].Answers) != 1 || result.Answers["fixture_choice"].Answers[0] != httpQuestionSecret {
				return errors.New("response lost exact typed answer mapping")
			}
			a.ResponseIDs = append(a.ResponseIDs, append(json.RawMessage(nil), wire.ID...))
			if e = persist(); e != nil {
				return e
			}
			wait := time.NewTimer(5 * time.Second)
			tick := time.NewTicker(5 * time.Millisecond)
			resolved := false
			for !resolved {
				select {
				case <-wait.C:
					return errors.New("owned response resolution barrier timed out")
				case <-tick.C:
					_, e = os.Stat(path + ".resolve")
					resolved = e == nil
				}
			}
			tick.Stop()
			wait.Stop()
			if e = send(map[string]any{"method": "serverRequest/resolved", "params": map[string]any{"threadId": httpQuestionThread, "requestId": rawID}}); e != nil {
				return e
			}
			if e = send(map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": httpQuestionThread, "turn": httpQuestionTurnReply("completed")}}); e != nil {
				return e
			}
			continue
		}
		a.Methods = append(a.Methods, wire.Method)
		if e = persist(); e != nil {
			return e
		}
		switch wire.Method {
		case "thread/start", "thread/resume":
			if e = send(map[string]any{"id": wire.ID, "result": httpQuestionThreadReply(httpQuestionThread)}); e != nil {
				return e
			}
		case "turn/start":
			var params struct {
				ThreadID string `json:"threadId"`
				Mode     struct {
					Mode     string `json:"mode"`
					Settings struct {
						Model string `json:"model"`
					} `json:"settings"`
				} `json:"collaborationMode"`
			}
			if json.Unmarshal(wire.Params, &params) != nil || params.ThreadID != httpQuestionThread || params.Mode.Mode != "plan" || params.Mode.Settings.Model != "fixture-model" || !a.Experimental {
				return errors.New("Plan mode did not bind negotiated actual acknowledged model/profile")
			}
			if e = send(map[string]any{"method": "turn/started", "params": map[string]any{"threadId": httpQuestionThread, "turn": httpQuestionTurnReply("inProgress")}}); e != nil {
				return e
			}
			if e = send(map[string]any{"id": wire.ID, "result": map[string]any{"turn": httpQuestionTurnReply("inProgress")}}); e != nil {
				return e
			}
			thread := httpQuestionThread
			if mode == "wrong-thread" {
				thread = "22222222-2222-4222-8222-222222222222"
			}
			if e = send(map[string]any{"id": rawID, "method": "item/tool/requestUserInput", "params": map[string]any{"threadId": thread, "turnId": httpQuestionTurn, "itemId": "fixture-question-item", "isBlocking": true, "questions": []any{map[string]any{"id": "fixture_choice", "header": "Choice", "question": "Choose the fixture direction", "isOther": true, "isSecret": true, "options": []any{map[string]any{"label": "Alpha", "description": "Fixture Alpha"}, map[string]any{"label": "Beta", "description": "Fixture Beta"}}}}}}); e != nil {
				return e
			}
		case "config/read":
			if e = send(map[string]any{"id": wire.ID, "result": map[string]any{"config": map[string]any{}}}); e != nil {
				return e
			}
		case "turn/interrupt":
			if e = send(map[string]any{"id": wire.ID, "result": map[string]any{}}); e != nil {
				return e
			}
			if e = send(map[string]any{"method": "serverRequest/resolved", "params": map[string]any{"threadId": httpQuestionThread, "requestId": rawID}}); e != nil {
				return e
			}
			if e = send(map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": httpQuestionThread, "turn": httpQuestionTurnReply("interrupted")}}); e != nil {
				return e
			}
		default:
			return errors.New("unexpected native question method")
		}
	}
}

func httpQuestionShellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
func httpQuestionWait(t *testing.T, what string, ready func() bool) {
	t.Helper()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		if ready() {
			return
		}
		select {
		case <-timer.C:
			t.Fatal(what)
		case <-tick.C:
		}
	}
}
func httpQuestionSnapshot(t *testing.T, f *fixture, id string) sessionmanager.NativeRequestsSnapshot {
	t.Helper()
	w := f.call(t, "owner", "GET", "/api/v1/sessions/"+id+"/control/requests", "")
	expect(t, w, 200)
	var snapshot sessionmanager.NativeRequestsSnapshot
	if e := json.Unmarshal(w.Body.Bytes(), &snapshot); e != nil {
		t.Fatal(e)
	}
	if snapshot.SessionID != id || snapshot.Requests == nil {
		t.Fatal("actual native request snapshot identity/array", w.Body.String())
	}
	return snapshot
}
func TestNativeQuestionsHTTPActualOwnedRequestAnswerSubmittedResolvedAndPrivacy(t *testing.T) {
	for _, mode := range []string{"numeric", "string"} {
		t.Run(mode, func(t *testing.T) {
			f := setup(t)
			opts := f.handler.(*handler).o
			dir := t.TempDir()
			program, audit := filepath.Join(dir, "owned-question-peer"), filepath.Join(dir, "audit.json")
			exe, e := os.Executable()
			if e != nil {
				t.Fatal(e)
			}
			script := "#!/bin/sh\nexport OTTO_NATIVE_QUESTION_MANAGER_HELPER=http\nexport OTTO_NATIVE_QUESTION_MODE=" + mode + "\nexport OTTO_NATIVE_QUESTION_AUDIT=" + httpQuestionShellQuote(audit) + "\nexec " + httpQuestionShellQuote(exe) + " '-test.run=^TestNativeHTTPQuestionStdioPeer$'\n"
			if e = os.WriteFile(program, []byte(script), 0700); e != nil {
				t.Fatal(e)
			}
			f.registry.Reload(map[string]meta.ProviderOverride{"codex": {Cmd: program, Args: []string{}}})
			launch := sessionmanager.Options{DataDir: t.TempDir(), Home: t.TempDir(), Isolated: true, Activity: f.activity, NativeExperimentalQualifier: func(ctx context.Context, prepared pty.PreparedStdio) (string, error) {
				if e := ctx.Err(); e != nil {
					return "", e
				}
				if prepared.Program != program {
					return "", errors.New("fixture qualifier must inspect selected inner executable")
				}
				return "0.165.0", nil
			}}
			f.manager = sessionmanager.New(f.repo, opts.Events, f.registry, launch)
			opts.Manager = f.manager
			f.handler, e = New(opts)
			if e != nil {
				t.Fatal(e)
			}
			w := f.call(t, "owner", "POST", "/api/v1/workspaces/"+f.ws.ID+"/sessions", `{"kind":"agent","provider":"codex","meta":{"agent_transport":"codex_app_server","native_experimental_api":true}}`)
			expect(t, w, 200)
			var row sessionmodel.Session
			if e = json.Unmarshal(w.Body.Bytes(), &row); e != nil || row.ID == "" {
				t.Fatal(e, w.Body.String())
			}
			control, e := f.manager.NativeControl(context.Background(), row.ID)
			if e != nil {
				t.Fatal(e)
			}
			prefix := "/api/v1/sessions/" + row.ID
			expect(t, f.call(t, "owner", "POST", prefix+"/control/attach", `{"epoch":"`+control.Epoch+`"}`), 200)
			epoch, e := strconv.ParseUint(control.Epoch, 10, 64)
			if e != nil {
				t.Fatal(e)
			}
			// Qualified checked Plan setup generates the real question. This increment
			// proves public request/answer, not a still-unimplemented public mode field.
			person := auth.WithRequestCredential(context.Background(), auth.RequestCredential{})
			if _, e = f.manager.HumanStartNativeTurnWithModeChecked(person, row.ID, f.users["owner"].ID, false, epoch, "ask fixture question", "plan", func(context.Context) error { return nil }); e != nil {
				t.Fatal(e)
			}
			var pending sessionmanager.NativeRequestsSnapshot
			httpQuestionWait(t, "owned native question never reached public read", func() bool { pending = httpQuestionSnapshot(t, f, row.ID); return len(pending.Requests) == 1 })
			q := pending.Requests[0]
			if q.Kind != "question" || q.State != "pending" || !q.Blocking || q.ThreadID != httpQuestionThread || q.TurnID != httpQuestionTurn || len(q.Questions) != 1 || !q.Questions[0].Secret {
				t.Fatal("actual question DTO lost native identity/state", q)
			}
			path := prefix + "/control/requests/" + q.ID + "/answer"
			answer := `{"epoch":"` + q.Epoch + `","answers":{"fixture_choice":["` + httpQuestionSecret + `"]}}`
			expect(t, f.call(t, "owner", "POST", path, answer, "X-Fixture-Agent", row.ID), 403)
			expect(t, f.call(t, "owner", "POST", path, answer, "X-Fixture-Share", row.ID, "X-Fixture-Role", "editor"), 403)
			expect(t, f.call(t, "owner", "POST", path, `{"epoch":"`+strconv.FormatUint(epoch+1, 10)+`","answers":{"fixture_choice":["Alpha"]}}`), 409)
			expect(t, f.call(t, "owner", "POST", path, `{"epoch":"`+q.Epoch+`","answers":{"unknown":["Alpha"]}}`), 400)
			wr := workspaces.New(f.store)
			if e = wr.SetMember(context.Background(), f.ws.ID, f.users["owner"].ID, workspaces.Viewer); e != nil {
				t.Fatal(e)
			}
			expect(t, f.call(t, "owner", "POST", path, answer), 403)
			if e = wr.SetMember(context.Background(), f.ws.ID, f.users["owner"].ID, workspaces.Admin); e != nil {
				t.Fatal(e)
			}
			w = f.call(t, "owner", "POST", path, answer)
			expect(t, w, 200)
			if strings.Contains(w.Body.String(), httpQuestionSecret) {
				t.Fatal("answer echoed into display snapshot")
			}
			var submitted sessionmanager.NativeRequestsSnapshot
			if e = json.Unmarshal(w.Body.Bytes(), &submitted); e != nil || len(submitted.Requests) != 1 || submitted.Requests[0].ID != q.ID || submitted.Requests[0].State != "submitted" {
				t.Fatal("HTTP ACK fabricated resolution or lost actual submitted state", w.Body.String(), e)
			}
			expect(t, f.call(t, "owner", "POST", path, answer), 409)
			if e = os.WriteFile(audit+".resolve", nil, 0600); e != nil {
				t.Fatal(e)
			}
			httpQuestionWait(t, "typed server resolution did not remove the actual request", func() bool { return len(httpQuestionSnapshot(t, f, row.ID).Requests) == 0 })
			httpQuestionWait(t, "real terminal turn did not complete", func() bool {
				next, e := f.manager.NativeControl(context.Background(), row.ID)
				return e == nil && next.State == "idle" && next.ActiveTurnID == nil
			})
			var recorded httpQuestionAudit
			raw, e := os.ReadFile(audit)
			if e != nil || json.Unmarshal(raw, &recorded) != nil {
				t.Fatal("owned peer audit missing", e)
			}
			want := `0`
			if mode == "string" {
				want = `"0"`
			}
			if len(recorded.ResponseIDs) != 1 || string(recorded.ResponseIDs[0]) != want || !recorded.Experimental {
				t.Fatal("response changed exact native RPC identity/profile", recorded)
			}
			var databaseSeq int
			var databaseName, databasePath string
			if e = f.store.Reader.QueryRow("PRAGMA database_list").Scan(&databaseSeq, &databaseName, &databasePath); e != nil || databaseName != "main" || databasePath == "" {
				t.Fatal("actual private state DB identity unavailable", e)
			}
			for _, root := range []string{launch.DataDir, launch.Home, dir, filepath.Dir(databasePath)} {
				if e = filepath.WalkDir(root, func(path string, d os.DirEntry, e error) error {
					if e != nil {
						return e
					}
					if d.Type().IsRegular() {
						raw, e := os.ReadFile(path)
						if e != nil {
							return e
						}
						if bytes.Contains(raw, []byte(httpQuestionSecret)) {
							return errors.New("answer persisted in owned data/home/audit")
						}
					}
					return nil
				}); e != nil {
					t.Fatal(e)
				}
			}
		})
	}
}
