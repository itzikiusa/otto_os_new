//go:build (darwin || linux) && cgo

package sessionmanager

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
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"otto/internal/auth"
	"otto/internal/codexapp"
	"otto/internal/core"
	"otto/internal/pty"
	"otto/internal/sessionmodel"
	"otto/internal/workspaces"
)

type nativeQuestionController interface {
	HumanStartNativeTurnWithModeChecked(context.Context, string, string, bool, uint64, string, string, func(context.Context) error) (string, error)
	HumanAnswerNativeQuestionsChecked(context.Context, string, string, bool, uint64, string, map[string][]string, func(context.Context) error) error
}

func requireNativeQuestionController(t *testing.T, m *Manager) nativeQuestionController {
	t.Helper()
	c, ok := any(m).(nativeQuestionController)
	if !ok {
		t.Fatal("actual Manager lacks checked native Plan turn and human question-response control")
	}
	return c
}

type nativeQuestionDTO struct {
	ID        string `json:"request_id"`
	Kind      string `json:"kind"`
	Epoch     string `json:"epoch"`
	Revision  string `json:"revision"`
	State     string `json:"state"`
	ThreadID  string `json:"thread_id"`
	TurnID    string `json:"turn_id"`
	Blocking  bool   `json:"is_blocking"`
	Questions []struct {
		ID     string `json:"id"`
		Secret bool   `json:"is_secret"`
		Other  bool   `json:"is_other"`
	} `json:"questions"`
}

func nativeQuestionSnapshot(t *testing.T, m *Manager, ctx context.Context, id string) []nativeQuestionDTO {
	t.Helper()
	method := reflect.ValueOf(m).MethodByName("NativeRequests")
	if !method.IsValid() {
		t.Fatal("actual Manager has no authorized native request snapshot")
	}
	result := method.Call([]reflect.Value{reflect.ValueOf(ctx), reflect.ValueOf(id)})
	if len(result) != 2 {
		t.Fatal("NativeRequests signature changed")
	}
	if !result[1].IsNil() {
		t.Fatal(result[1].Interface())
	}
	raw, e := json.Marshal(result[0].Interface())
	if e != nil {
		t.Fatal(e)
	}
	var snapshot struct {
		SessionID string              `json:"session_id"`
		Requests  []nativeQuestionDTO `json:"requests"`
	}
	if e = json.Unmarshal(raw, &snapshot); e != nil || snapshot.SessionID != id {
		t.Fatal("request snapshot lost original Session", e)
	}
	return snapshot.Requests
}
func nativeQuestionPerson() context.Context {
	return auth.WithRequestCredential(context.Background(), auth.RequestCredential{})
}

type nativeQuestionAudit struct {
	PID          int               `json:"pid"`
	Initialized  bool              `json:"initialized"`
	Experimental bool              `json:"experimental"`
	Methods      []string          `json:"methods"`
	ResponseIDs  []json.RawMessage `json:"response_ids"`
}

func TestNativeQuestionManagerPeer(t *testing.T) {
	if os.Getenv("OTTO_NATIVE_QUESTION_MANAGER_HELPER") != "1" {
		return
	}
	time.AfterFunc(20*time.Second, func() { os.Exit(74) })
	if e := runNativeQuestionManagerPeer(); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(73)
	}
	os.Exit(0)
}
func runNativeQuestionManagerPeer() error {
	path, mode := os.Getenv("OTTO_NATIVE_QUESTION_AUDIT"), os.Getenv("OTTO_NATIVE_QUESTION_MODE")
	a := nativeQuestionAudit{PID: os.Getpid(), Methods: []string{}, ResponseIDs: []json.RawMessage{}}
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
	read := func(r *bufio.Reader) (nativeManagerWire, error) {
		line, e := r.ReadBytes('\n')
		if e != nil {
			return nativeManagerWire{}, e
		}
		var m nativeManagerWire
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
		// nativeManagerWire deliberately has no result field. Read a separate local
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
			if json.Unmarshal(wire.Result, &result) != nil || len(result.Answers) != 1 || len(result.Answers["fixture_choice"].Answers) != 1 {
				return errors.New("response lost exact typed answer mapping")
			}
			a.ResponseIDs = append(a.ResponseIDs, append(json.RawMessage(nil), wire.ID...))
			if e = persist(); e != nil {
				return e
			}
			if e = send(map[string]any{"method": "serverRequest/resolved", "params": map[string]any{"threadId": nativeThreadFixtureID, "requestId": rawID}}); e != nil {
				return e
			}
			if e = send(map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": nativeThreadFixtureID, "turn": nativeTurnFixture("completed")}}); e != nil {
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
			if e = send(map[string]any{"id": wire.ID, "result": nativeThreadFixtureResponse(nativeThreadFixtureID)}); e != nil {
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
			if json.Unmarshal(wire.Params, &params) != nil || params.ThreadID != nativeThreadFixtureID || params.Mode.Mode != "plan" || params.Mode.Settings.Model != "fixture-model" || !a.Experimental {
				return errors.New("Plan mode did not bind negotiated actual acknowledged model/profile")
			}
			if e = send(map[string]any{"method": "turn/started", "params": map[string]any{"threadId": nativeThreadFixtureID, "turn": nativeTurnFixture("inProgress")}}); e != nil {
				return e
			}
			// Positive fixtures remain asynchronous after ACK. The wrong-thread
			// case withholds ACK so ignored requests cannot count as rejected control.
			if mode != "wrong-thread" {
				if e = send(map[string]any{"id": wire.ID, "result": map[string]any{"turn": nativeTurnFixture("inProgress")}}); e != nil {
					return e
				}
			}
			thread := nativeThreadFixtureID
			if mode == "wrong-thread" {
				thread = "22222222-2222-4222-8222-222222222222"
			}
			if e = send(map[string]any{"id": rawID, "method": "item/tool/requestUserInput", "params": map[string]any{"threadId": thread, "turnId": nativeTurnFixtureID, "itemId": "fixture-question-item", "isBlocking": true, "questions": []any{map[string]any{"id": "fixture_choice", "header": "Choice", "question": "Choose the fixture direction", "isOther": true, "isSecret": true, "options": []any{map[string]any{"label": "Alpha", "description": "Fixture Alpha"}, map[string]any{"label": "Beta", "description": "Fixture Beta"}}}}}}); e != nil {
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
			if e = send(map[string]any{"method": "serverRequest/resolved", "params": map[string]any{"threadId": nativeThreadFixtureID, "requestId": rawID}}); e != nil {
				return e
			}
			if e = send(map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": nativeThreadFixtureID, "turn": nativeTurnFixture("interrupted")}}); e != nil {
				return e
			}
		default:
			return errors.New("unexpected native question method")
		}
	}
}
func nativeQuestionManagerCommand(t *testing.T, ws workspaces.Workspace, mode string) (pty.CommandSpec, string) {
	t.Helper()
	dir := t.TempDir()
	wrapper := filepath.Join(dir, "question peer")
	audit := filepath.Join(dir, "audit.json")
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(wrapper, []byte("#!/bin/sh\nexec \"$OTTO_NATIVE_QUESTION_EXE\" '-test.run=^TestNativeQuestionManagerPeer$'\n"), 0700); e != nil {
		t.Fatal(e)
	}
	return pty.CommandSpec{Program: wrapper, Args: []string{"app-server", "--listen", "stdio://"}, CWD: &ws.RootPath, Env: [][2]string{{"OTTO_NATIVE_QUESTION_MANAGER_HELPER", "1"}, {"OTTO_NATIVE_QUESTION_EXE", exe}, {"OTTO_NATIVE_QUESTION_AUDIT", audit}, {"OTTO_NATIVE_QUESTION_MODE", mode}}}, audit
}
func nativeQuestionManagerLog(t *testing.T, path string) nativeQuestionAudit {
	t.Helper()
	var a nativeQuestionAudit
	eventually(t, "owned native question peer never initialized", func() bool {
		b, e := os.ReadFile(path)
		return e == nil && json.Unmarshal(b, &a) == nil && a.Initialized
	})
	return a
}
func qualifyNativeQuestionFixture(t *testing.T, m *Manager, program, version string) {
	t.Helper()
	field := reflect.ValueOf(&m.options).Elem().FieldByName("NativeExperimentalQualifier")
	if !field.IsValid() || !field.CanSet() {
		t.Fatal("native experimental profile lacks trusted resolved-binary qualification seam")
	}
	qualifier := func(ctx context.Context, prepared pty.PreparedStdio) (string, error) {
		if e := ctx.Err(); e != nil {
			return "", e
		}
		if prepared.Program != program {
			return "", failure(core.Conflict, "qualifier did not inspect selected inner executable")
		}
		return version, nil
	}
	value := reflect.ValueOf(qualifier)
	if !value.Type().AssignableTo(field.Type()) {
		t.Fatal("native qualifier contract changed", field.Type())
	}
	field.Set(value)
}
func nativeQuestionManagerFixture(t *testing.T, mode string) (*Manager, nativeQuestionController, sessionmodel.Session, string, uint64, nativeQuestionDTO) {
	t.Helper()
	m, _, _, ws := fixture(t)
	m.options.Isolated = true
	c := requireNativeQuestionController(t, m)
	spec, path := nativeQuestionManagerCommand(t, ws, mode)
	qualifyNativeQuestionFixture(t, m, spec.Program, "0.165.0")
	row := createNativeManagerRow(t, m, ws, spec, `{"agent_transport":"codex_app_server","native_experimental_api":true}`)
	_ = attachNativeThread(t, m, row.ID)
	epoch := nativeThreadEpoch(t, m, row.ID)
	if _, e := c.HumanStartNativeTurnWithModeChecked(nativeQuestionPerson(), row.ID, "owner", false, epoch, "ask a native question", "plan", func(context.Context) error { return nil }); e != nil {
		t.Fatal(e)
	}
	var request nativeQuestionDTO
	eventually(t, "actual native question was not registered", func() bool {
		list := nativeQuestionSnapshot(t, m, nativeQuestionPerson(), row.ID)
		if len(list) == 1 {
			request = list[0]
		}
		return len(list) == 1
	})
	return m, c, row, path, epoch, request
}

func TestManagerNativeQuestionActualRequestExactIDHumanAnswerAndNoAnswerPersistence(t *testing.T) {
	for _, mode := range []string{"numeric", "string"} {
		t.Run(mode, func(t *testing.T) {
			m, c, row, path, epoch, q := nativeQuestionManagerFixture(t, mode)
			if q.ID == "" || q.Kind != "question" || q.State != "pending" || q.ThreadID != nativeThreadFixtureID || q.TurnID != nativeTurnFixtureID || !q.Blocking || len(q.Questions) != 1 || !q.Questions[0].Secret || !q.Questions[0].Other {
				t.Fatal("native DTO lost actual request semantics", q)
			}
			var count int
			var storedEpoch, storedRevision string
			if e := m.repo.Pool().Reader.QueryRow(`SELECT count(*),CAST(epoch AS TEXT),CAST(revision AS TEXT) FROM session_native_notices WHERE session_id=? AND kind='question'`, row.ID).Scan(&count, &storedEpoch, &storedRevision); e != nil || count != 1 || storedEpoch != q.Epoch || storedRevision != q.Revision {
				t.Fatal("actual question did not use original atomic notice tuple", count, storedEpoch, storedRevision, e)
			}
			const secret = "native-answer-private-canary-20261029"
			if e := c.HumanAnswerNativeQuestionsChecked(nativeQuestionPerson(), row.ID, "owner", false, epoch, q.ID, map[string][]string{"fixture_choice": {secret}}, func(context.Context) error { return nil }); e != nil {
				t.Fatal(e)
			}
			eventually(t, "actual resolved callback did not close native request", func() bool { return len(nativeQuestionSnapshot(t, m, nativeQuestionPerson(), row.ID)) == 0 })
			log := nativeQuestionManagerLog(t, path)
			want := `0`
			if mode == "string" {
				want = `"0"`
			}
			if len(log.ResponseIDs) != 1 || string(log.ResponseIDs[0]) != want || !log.Experimental {
				t.Fatal("real native response identity/negotiation changed", log)
			}
			for _, root := range []string{m.options.DataDir, m.options.Home} {
				if e := filepath.WalkDir(root, func(path string, d os.DirEntry, e error) error {
					if e != nil {
						return e
					}
					if d.Type().IsRegular() {
						body, e := os.ReadFile(path)
						if e != nil {
							return e
						}
						if bytes.Contains(body, []byte(secret)) {
							return errors.New("native answer persisted in owned state/home")
						}
					}
					return nil
				}); e != nil {
					t.Fatal(e)
				}
			}
			e := c.HumanAnswerNativeQuestionsChecked(nativeQuestionPerson(), row.ID, "owner", false, epoch, q.ID, map[string][]string{"fixture_choice": {secret}}, func(context.Context) error { return nil })
			nativeThreadErrorKind(t, e, core.Conflict)
		})
	}
}
func TestManagerNativeQuestionDeniesAgentShareStaleAndInvalidAnswerWithoutWriting(t *testing.T) {
	m, c, row, path, epoch, q := nativeQuestionManagerFixture(t, "numeric")
	answers := map[string][]string{"fixture_choice": {"Alpha"}}
	for _, attempt := range []struct {
		ctx     context.Context
		scoped  bool
		epoch   uint64
		answers map[string][]string
		want    core.Kind
	}{{context.Background(), false, epoch, answers, core.Forbidden}, {auth.WithRequestCredential(context.Background(), auth.RequestCredential{Agent: true}), false, epoch, answers, core.Forbidden}, {nativeQuestionPerson(), true, epoch, answers, core.Forbidden}, {nativeQuestionPerson(), false, epoch + 1, answers, core.Conflict}, {nativeQuestionPerson(), false, epoch, map[string][]string{"unknown": {"Alpha"}}, core.Invalid}, {nativeQuestionPerson(), false, epoch, map[string][]string{"fixture_choice": {}}, core.Invalid}} {
		e := c.HumanAnswerNativeQuestionsChecked(attempt.ctx, row.ID, "owner", attempt.scoped, attempt.epoch, q.ID, attempt.answers, func(context.Context) error { return nil })
		nativeThreadErrorKind(t, e, attempt.want)
	}
	if len(nativeQuestionManagerLog(t, path).ResponseIDs) != 0 {
		t.Fatal("rejected human decision reached actual peer")
	}
	if len(nativeQuestionSnapshot(t, m, nativeQuestionPerson(), row.ID)) != 1 {
		t.Fatal("prewrite rejection consumed pending question")
	}
}
func TestManagerNativeQuestionQueuedAnswerRechecksActualRoomDriver(t *testing.T) {
	m, c, row, path, epoch, q := nativeQuestionManagerFixture(t, "numeric")
	if e := m.BeginRoomAuthority(context.Background(), row.ID, "question-room", "owner", "owner"); e != nil {
		t.Fatal(e)
	}
	a, e := m.nativeAdmission(context.Background(), row.ID, "owner", false, epoch, func(context.Context) error { return nil }, nil)
	if e != nil {
		t.Fatal(e)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	first := make(chan error, 1)
	go func() {
		first <- a.client.CallChecked(context.Background(), "config/read", map[string]any{}, nil, func(ctx context.Context) (func(), error) {
			close(entered)
			select {
			case <-release:
				return func() {}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		})
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("real writer did not enter queue barrier")
	}
	done := make(chan error, 1)
	go func() {
		done <- c.HumanAnswerNativeQuestionsChecked(nativeQuestionPerson(), row.ID, "owner", false, epoch, q.ID, map[string][]string{"fixture_choice": {"Alpha"}}, func(context.Context) error { return nil })
	}()
	eventually(t, "native answer never queued behind actual writer", func() bool {
		buf := make([]byte, 256*1024)
		n := runtime.Stack(buf, true)
		for _, stack := range strings.Split(string(buf[:n]), "\n\n") {
			if strings.Contains(stack, "HumanAnswerNativeQuestionsChecked(") && strings.Contains(stack, "sendFrameChecked(") {
				return true
			}
		}
		return false
	})
	guest := "guest"
	if _, e = m.SetRoomDriver(context.Background(), row.ID, "question-room", &guest); e != nil {
		t.Fatal(e)
	}
	unblock()
	if e = <-first; e != nil {
		t.Fatal(e)
	}
	select {
	case e = <-done:
		nativeThreadErrorKind(t, e, core.Forbidden)
	case <-time.After(3 * time.Second):
		t.Fatal("revoked queued answer did not settle")
	}
	if len(nativeQuestionManagerLog(t, path).ResponseIDs) != 0 {
		t.Fatal("stale room authority answered native question")
	}
	if len(nativeQuestionSnapshot(t, m, nativeQuestionPerson(), row.ID)) != 1 {
		t.Fatal("room denial fabricated question resolution")
	}
}
func TestManagerNativeQuestionInterruptAndRetirementNeverResurrectPendingDecisions(t *testing.T) {
	for _, operation := range []string{"interrupt", "suspend"} {
		t.Run(operation, func(t *testing.T) {
			m, c, row, path, epoch, q := nativeQuestionManagerFixture(t, "numeric")
			log := nativeQuestionManagerLog(t, path)
			var e error
			if operation == "interrupt" {
				e = m.HumanInterruptNativeTurnChecked(nativeQuestionPerson(), row.ID, "owner", false, epoch, nativeTurnFixtureID, func(context.Context) error { return nil })
			} else {
				e = m.Suspend(context.Background(), row.ID)
			}
			if e != nil {
				t.Fatal(e)
			}
			eventually(t, "actual resolution/retirement retained a live pending decision", func() bool { return len(nativeQuestionSnapshot(t, m, nativeQuestionPerson(), row.ID)) == 0 })
			if operation == "suspend" {
				assertNativeManagerChildReaped(t, log.PID)
			}
			e = c.HumanAnswerNativeQuestionsChecked(nativeQuestionPerson(), row.ID, "owner", false, epoch, q.ID, map[string][]string{"fixture_choice": {"Alpha"}}, func(context.Context) error { return nil })
			nativeThreadErrorKind(t, e, core.Conflict)
			if len(nativeQuestionManagerLog(t, path).ResponseIDs) != 0 {
				t.Fatal("interrupt/retirement replayed a question answer")
			}
		})
	}
}
func TestManagerNativeQuestionRejectsUnqualifiedVersionBeforeChildLaunch(t *testing.T) {
	m, _, _, ws := fixture(t)
	m.options.Isolated = true
	_ = requireNativeQuestionController(t, m)
	spec, path := nativeQuestionManagerCommand(t, ws, "numeric")
	qualifyNativeQuestionFixture(t, m, spec.Program, "0.164.0")
	provider := "codex"
	_, e := m.Create(context.Background(), ws, "owner", CreateRequest{Kind: sessionmodel.Agent, Provider: &provider, Meta: json.RawMessage(`{"agent_transport":"codex_app_server","native_experimental_api":true}`)}, &spec)
	nativeThreadErrorKind(t, e, core.Conflict)
	if _, e = os.Stat(path); !errors.Is(e, os.ErrNotExist) {
		t.Fatal("unqualified experimental profile launched child", e)
	}
}

func TestManagerNativeQuestionDefaultStableProfileDoesNotEnableExperimentalOrPlan(t *testing.T) {
	m, _, _, ws := fixture(t)
	m.options.Isolated = true
	c := requireNativeQuestionController(t, m)
	spec, path := nativeQuestionManagerCommand(t, ws, "numeric")
	row := createNativeManagerRow(t, m, ws, spec, `{"agent_transport":"codex_app_server"}`)
	_ = attachNativeThread(t, m, row.ID)
	if nativeQuestionManagerLog(t, path).Experimental {
		t.Fatal("default stable native profile enabled experimental API")
	}
	_, e := c.HumanStartNativeTurnWithModeChecked(nativeQuestionPerson(), row.ID, "owner", false, nativeThreadEpoch(t, m, row.ID), "must remain draft", "plan", func(context.Context) error { return nil })
	nativeThreadErrorKind(t, e, core.Conflict)
	log := nativeQuestionManagerLog(t, path)
	if len(log.Methods) != 1 || log.Methods[0] != "thread/start" {
		t.Fatal("unqualified Plan input reached actual native peer", log.Methods)
	}
	control, e := m.NativeControl(context.Background(), row.ID)
	if e != nil || control.Capabilities.NativeQuestions {
		t.Fatal("default profile advertised native questions", control, e)
	}
}
func TestManagerNativeQuestionForeignThreadRequestFailsClosedWithoutNotice(t *testing.T) {
	m, _, _, ws := fixture(t)
	m.options.Isolated = true
	c := requireNativeQuestionController(t, m)
	spec, path := nativeQuestionManagerCommand(t, ws, "wrong-thread")
	qualifyNativeQuestionFixture(t, m, spec.Program, "0.165.0")
	row := createNativeManagerRow(t, m, ws, spec, `{"agent_transport":"codex_app_server","native_experimental_api":true}`)
	_ = attachNativeThread(t, m, row.ID)
	log := nativeQuestionManagerLog(t, path)
	_, requestError := c.HumanStartNativeTurnWithModeChecked(nativeQuestionPerson(), row.ID, "owner", false, nativeThreadEpoch(t, m, row.ID), "foreign request must not become a human prompt", "plan", func(context.Context) error { return nil })
	if !errors.Is(requestError, codexapp.ErrClosed) {
		t.Fatal("foreign request did not close pending control; timeout or ignored request is not success", requestError)
	}
	assertNativeManagerChildReaped(t, log.PID)
	if len(nativeQuestionSnapshot(t, m, nativeQuestionPerson(), row.ID)) != 0 {
		t.Fatal("foreign thread request became current session control")
	}
	var count int
	if e := m.repo.Pool().Reader.QueryRow(`SELECT count(*) FROM session_native_notices WHERE session_id=? AND kind='question'`, row.ID).Scan(&count); e != nil || count != 0 {
		t.Fatal("foreign thread request raised durable question attention", count, e)
	}
}
