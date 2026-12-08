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
	"testing"
	"time"

	"otto/internal/core"
	"otto/internal/pty"
	"otto/internal/sessionmodel"
	"otto/internal/workspaces"
)

// This explicit operation preserves bootstrap-only Create compatibility. No
// arbitrary RPC methods, executable paths, homes, or provider thread IDs arrive
// from a caller; resume obtains its identity from the original Session row.
type nativeThreadController interface {
	HumanAttachNativeThreadChecked(context.Context, string, string, bool, uint64, func(context.Context) error) (sessionmodel.Session, error)
}

func requireNativeThreadController(t *testing.T, m *Manager) nativeThreadController {
	t.Helper()
	api, ok := any(m).(nativeThreadController)
	if !ok {
		t.Fatal("actual Manager has no checked native thread attachment; initialized stdio alone does not create or resume a conversation")
	}
	return api
}

const nativeThreadFixtureID = "11111111-1111-4111-8111-111111111111"

type nativeThreadAudit struct {
	PID         int                 `json:"pid"`
	Initialized bool                `json:"initialized"`
	Requests    []nativeManagerWire `json:"requests"`
}

func TestNativeThreadStdioPeerProcess(t *testing.T) {
	if os.Getenv("OTTO_NATIVE_THREAD_HELPER") != "1" {
		return
	}
	time.AfterFunc(20*time.Second, func() { os.Exit(74) })
	if err := runNativeThreadStdioPeer(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(73)
	}
	os.Exit(0)
}

func runNativeThreadStdioPeer() error {
	path, mode := os.Getenv("OTTO_NATIVE_THREAD_AUDIT"), os.Getenv("OTTO_NATIVE_THREAD_MODE")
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
	send := func(value any) error { return json.NewEncoder(os.Stdout).Encode(value) }
	first, e := read()
	if e != nil {
		return e
	}
	if first.Method != "initialize" || len(first.ID) == 0 {
		return errors.New("first native frame was not initialize")
	}
	if e = send(map[string]any{"id": first.ID, "result": map[string]any{"userAgent": "native-thread-fixture"}}); e != nil {
		return e
	}
	second, e := read()
	if e != nil {
		return e
	}
	if second.Method != "initialized" || len(second.ID) != 0 {
		return errors.New("initialized notification missing")
	}
	audit.Initialized = true
	if e = persist(); e != nil {
		return e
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
			var params map[string]json.RawMessage
			if json.Unmarshal(m.Params, &params) != nil {
				return errors.New("thread params are not an object")
			}
			// Protocol fields follow the version-exact installed Codex 0.165 schema.
			// This first backend-only profile is deliberately read-only/untrusted.
			cwd, _ := os.Getwd()
			var selectedCWD string
			if json.Unmarshal(params["cwd"], &selectedCWD) != nil || selectedCWD != cwd {
				return errors.New("native thread did not preserve exact prepared session cwd")
			}
			for key, want := range map[string]string{"approvalPolicy": "untrusted", "approvalsReviewer": "user", "sandbox": "read-only"} {
				var got string
				if json.Unmarshal(params[key], &got) != nil || got != want {
					return fmt.Errorf("native thread policy %s=%q want=%q", key, got, want)
				}
			}
			if m.Method == "thread/resume" {
				var id string
				if json.Unmarshal(params["threadId"], &id) != nil || id != nativeThreadFixtureID {
					return errors.New("resume selected another native thread")
				}
			}
			for _, key := range []string{"path", "history", "forkedFromId"} {
				if _, ok := params[key]; ok {
					return fmt.Errorf("unsafe client thread override: %s", key)
				}
			}
			if mode == "hold-thread" {
				for {
					if _, e = os.Stat(path + ".release"); e == nil {
						break
					}
					time.Sleep(time.Millisecond)
				}
			}
			id := nativeThreadFixtureID
			if mode == "empty-thread" {
				id = ""
			}
			if mode == "wrong-resume" && m.Method == "thread/resume" {
				id = "22222222-2222-4222-8222-222222222222"
			}
			if e = send(map[string]any{"id": m.ID, "result": nativeThreadFixtureResponse(id)}); e != nil {
				return e
			}
		case "turn/start":
			var params struct {
				ThreadID string `json:"threadId"`
				Input    []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"input"`
			}
			if json.Unmarshal(m.Params, &params) != nil || params.ThreadID != nativeThreadFixtureID || len(params.Input) != 1 || params.Input[0].Type != "text" {
				return errors.New("turn/start did not use exact native thread and typed text input")
			}
			if mode == "reject-turn" {
				if e = send(map[string]any{"id": m.ID, "error": map[string]any{"code": -32000, "message": "fixture native turn refused"}}); e != nil {
					return e
				}
				continue
			}
			if mode == "hold-turn-ack" {
				for {
					if _, e = os.Stat(path + ".release"); e == nil {
						break
					}
					time.Sleep(time.Millisecond)
				}
			}
			started := nativeTurnFixture("inProgress")
			if e = send(map[string]any{"method": "turn/started", "params": map[string]any{"threadId": nativeThreadFixtureID, "turn": started}}); e != nil {
				return e
			}
			if mode == "complete-before-ack" {
				if e = sendNativeTurnCompletion(send, params.Input[0].Text); e != nil {
					return e
				}
			}
			if e = send(map[string]any{"id": m.ID, "result": map[string]any{"turn": started}}); e != nil {
				return e
			}
		case "turn/interrupt":
			var params struct {
				ThreadID string `json:"threadId"`
				TurnID   string `json:"turnId"`
			}
			if json.Unmarshal(m.Params, &params) != nil || params.ThreadID != nativeThreadFixtureID || params.TurnID != nativeTurnFixtureID {
				return errors.New("interrupt targeted wrong native turn")
			}
			if e = send(map[string]any{"id": m.ID, "result": map[string]any{}}); e != nil {
				return e
			}
			for {
				if _, e = os.Stat(path + ".release"); e == nil {
					break
				}
				time.Sleep(time.Millisecond)
			}
			if e = send(map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": nativeThreadFixtureID, "turn": nativeTurnFixture("interrupted")}}); e != nil {
				return e
			}
		case "config/read":
			if e = send(map[string]any{"id": m.ID, "result": map[string]any{"config": map[string]any{}}}); e != nil {
				return e
			}
		default:
			return fmt.Errorf("unexpected automatic input or turn at thread boundary: %s", m.Method)
		}
	}
}

// Required fields copied as protocol facts from generated ThreadStartResponse /
// Thread definitions, not implementation logic. No provider model is contacted.
func nativeThreadFixtureResponse(id string) map[string]any {
	cwd, _ := os.Getwd()
	return map[string]any{"approvalPolicy": "untrusted", "approvalsReviewer": "user", "cwd": cwd, "model": "fixture-model", "modelProvider": "openai", "sandbox": map[string]any{"type": "readOnly", "networkAccess": false}, "thread": map[string]any{"cliVersion": "0.165.0", "createdAt": int64(1793188800), "updatedAt": int64(1793188800), "cwd": cwd, "ephemeral": false, "id": id, "modelProvider": "openai", "preview": "", "projectId": nil, "sessionId": id, "source": "appServer", "status": map[string]any{"type": "idle"}, "turns": []any{}}}
}

func nativeThreadCommand(t *testing.T, ws workspaces.Workspace, mode string) (pty.CommandSpec, string) {
	t.Helper()
	dir := t.TempDir()
	wrapper := filepath.Join(dir, "native thread peer")
	audit := filepath.Join(dir, "thread.json")
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	script := "#!/bin/sh\nexec \"$OTTO_NATIVE_THREAD_EXE\" '-test.run=^TestNativeThreadStdioPeerProcess$'\n"
	if e = os.WriteFile(wrapper, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	return pty.CommandSpec{Program: wrapper, Args: []string{"app-server", "--listen", "stdio://"}, CWD: &ws.RootPath, Env: [][2]string{{"OTTO_NATIVE_THREAD_HELPER", "1"}, {"OTTO_NATIVE_THREAD_EXE", exe}, {"OTTO_NATIVE_THREAD_AUDIT", audit}, {"OTTO_NATIVE_THREAD_MODE", mode}}}, audit
}
func nativeThreadLog(t *testing.T, path string) nativeThreadAudit {
	t.Helper()
	var a nativeThreadAudit
	eventually(t, "native thread peer never initialized", func() bool {
		b, e := os.ReadFile(path)
		return e == nil && json.Unmarshal(b, &a) == nil && a.Initialized
	})
	return a
}
func nativeThreadEpoch(t *testing.T, m *Manager, id string) uint64 {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.sessions[id]
	if !nativeAliveLocked(s) {
		t.Fatal("native thread fixture has no actual live generation")
	}
	return s.native.epoch
}
func attachNativeThread(t *testing.T, m *Manager, id string) sessionmodel.Session {
	t.Helper()
	api := requireNativeThreadController(t, m)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	row, e := api.HumanAttachNativeThreadChecked(ctx, id, "owner", false, nativeThreadEpoch(t, m, id), func(context.Context) error { return nil })
	if e != nil {
		t.Fatal(e)
	}
	return row
}
func nativeThreadErrorKind(t *testing.T, e error, want core.Kind) {
	t.Helper()
	var domain core.Error
	if !errors.As(e, &domain) || domain.Kind != want {
		t.Fatalf("native thread boundary error=%v want=%v", e, want)
	}
}

func TestManagerNativeThreadAttachPersistsOnlyActualAcknowledgedIdentity(t *testing.T) {
	m, repo, _, ws := fixture(t)
	m.options.Isolated = true
	spec, path := nativeThreadCommand(t, ws, "")
	row := createNativeManagerRow(t, m, ws, spec, `{"agent_transport":"codex_app_server"}`)
	a := nativeThreadLog(t, path)
	if row.ProviderSessionID != nil {
		t.Fatal("bootstrap fabricated a provider identity")
	}
	attached := attachNativeThread(t, m, row.ID)
	if attached.ID != row.ID || attached.WorkspaceID != ws.ID || attached.CreatedBy != row.CreatedBy || attached.ProviderSessionID == nil || *attached.ProviderSessionID != nativeThreadFixtureID {
		t.Fatalf("thread attachment replaced original session or invented identity: %+v", attached)
	}
	fresh, e := repo.Get(context.Background(), row.ID)
	if e != nil || fresh.ProviderSessionID == nil || *fresh.ProviderSessionID != nativeThreadFixtureID {
		t.Fatalf("thread response was not durably persisted: %+v %v", fresh, e)
	}
	if m.LiveHandle(row.ID) != nil || !m.IsLive(row.ID) || m.LiveCount() != 1 {
		t.Fatal("thread attachment created another process/session model")
	}
	log := nativeThreadLog(t, path)
	if log.PID != a.PID || len(log.Requests) != 1 || log.Requests[0].Method != "thread/start" {
		t.Fatalf("attachment did not use existing native owner exactly once: %+v", log)
	}
	_ = attachNativeThread(t, m, row.ID)
	if log = nativeThreadLog(t, path); len(log.Requests) != 1 {
		t.Fatal("repeated attachment silently created or resumed a second native thread")
	}
	if e = m.HumanInput(context.Background(), row.ID, "owner", false, true, []byte("must not corrupt JSON")); e == nil {
		t.Fatal("thread attachment enabled arbitrary terminal bytes")
	}
}

func TestManagerNativeThreadAttachRejectsStaleEpochAndRevokedRoleBeforeWrite(t *testing.T) {
	m, repo, _, ws := fixture(t)
	m.options.Isolated = true
	spec, path := nativeThreadCommand(t, ws, "")
	row := createNativeManagerRow(t, m, ws, spec, `{"agent_transport":"codex_app_server"}`)
	api := requireNativeThreadController(t, m)
	epoch := nativeThreadEpoch(t, m, row.ID)
	_, e := api.HumanAttachNativeThreadChecked(context.Background(), row.ID, "owner", false, epoch+1, func(context.Context) error { return nil })
	nativeThreadErrorKind(t, e, core.Conflict)
	denied := failure(core.Forbidden, "workspace membership revoked")
	_, e = api.HumanAttachNativeThreadChecked(context.Background(), row.ID, "owner", false, epoch, func(context.Context) error { return denied })
	nativeThreadErrorKind(t, e, core.Forbidden)
	log := nativeThreadLog(t, path)
	if len(log.Requests) != 0 {
		t.Fatalf("rejected authority reached actual native peer: %+v", log.Requests)
	}
	fresh, e := repo.Get(context.Background(), row.ID)
	if e != nil || fresh.ProviderSessionID != nil || !m.IsLive(row.ID) {
		t.Fatal("prewrite rejection changed original session/process")
	}
}

func TestManagerNativeThreadAttachCancellationAfterWriteRetiresAndNeverReplays(t *testing.T) {
	m, repo, _, ws := fixture(t)
	m.options.Isolated = true
	spec, path := nativeThreadCommand(t, ws, "hold-thread")
	row := createNativeManagerRow(t, m, ws, spec, `{"agent_transport":"codex_app_server"}`)
	api := requireNativeThreadController(t, m)
	epoch := nativeThreadEpoch(t, m, row.ID)
	a := nativeThreadLog(t, path)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, e := api.HumanAttachNativeThreadChecked(ctx, row.ID, "owner", false, epoch, func(context.Context) error { return nil })
		done <- e
	}()
	eventually(t, "real peer did not receive thread request", func() bool { return len(nativeThreadLog(t, path).Requests) == 1 })
	cancel()
	select {
	case e := <-done:
		if !errors.Is(e, context.Canceled) {
			t.Fatalf("canceled thread operation lost cause: %v", e)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("canceled thread attachment did not join native owner")
	}
	assertNativeManagerChildReaped(t, a.PID)
	fresh, e := repo.Get(context.Background(), row.ID)
	if e != nil || fresh.ProviderSessionID != nil || m.IsLive(row.ID) {
		t.Fatalf("ambiguous thread attachment invented identity or kept writer live: %+v %v", fresh, e)
	}
	if e = m.EnsureLive(context.Background(), row.ID); e == nil {
		t.Fatal("identity-unknown thread attachment was automatically replayed on resume")
	}
}

func TestManagerNativeThreadEmptyIdentityFailsClosed(t *testing.T) {
	m, repo, _, ws := fixture(t)
	m.options.Isolated = true
	spec, path := nativeThreadCommand(t, ws, "empty-thread")
	row := createNativeManagerRow(t, m, ws, spec, `{"agent_transport":"codex_app_server"}`)
	api := requireNativeThreadController(t, m)
	a := nativeThreadLog(t, path)
	if _, e := api.HumanAttachNativeThreadChecked(context.Background(), row.ID, "owner", false, nativeThreadEpoch(t, m, row.ID), func(context.Context) error { return nil }); e == nil {
		t.Fatal("empty native thread identity was accepted")
	}
	assertNativeManagerChildReaped(t, a.PID)
	fresh, e := repo.Get(context.Background(), row.ID)
	if e != nil || fresh.ProviderSessionID != nil || m.IsLive(row.ID) {
		t.Fatal("malformed native result published usable thread state")
	}
}

func TestManagerNativeThreadStaleResponseCannotPersistIntoReplacementSlot(t *testing.T) {
	m, repo, _, ws := fixture(t)
	m.options.Isolated = true
	spec, path := nativeThreadCommand(t, ws, "hold-thread")
	row := createNativeManagerRow(t, m, ws, spec, `{"agent_transport":"codex_app_server"}`)
	api := requireNativeThreadController(t, m)
	epoch := nativeThreadEpoch(t, m, row.ID)
	a := nativeThreadLog(t, path)
	done := make(chan error, 1)
	go func() {
		_, e := api.HumanAttachNativeThreadChecked(context.Background(), row.ID, "owner", false, epoch, func(context.Context) error { return nil })
		done <- e
	}()
	eventually(t, "thread request not sent", func() bool { return len(nativeThreadLog(t, path).Requests) == 1 })
	m.mu.Lock()
	replacement := newSessionState(row.ID)
	replacement.durable = true
	m.sessions[row.ID] = replacement
	m.ingestTokens[row.ID] = "replacement-native-token"
	m.mu.Unlock()
	if e := os.WriteFile(path+".release", []byte("respond"), 0600); e != nil {
		t.Fatal(e)
	}
	select {
	case e := <-done:
		if e == nil {
			t.Fatal("old native thread response admitted under replacement slot")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("stale native thread call did not join")
	}
	assertNativeManagerChildReaped(t, a.PID)
	fresh, e := repo.Get(context.Background(), row.ID)
	if e != nil || fresh.ProviderSessionID != nil {
		t.Fatal("old thread response overwrote replacement durable identity")
	}
	m.mu.Lock()
	same, token := m.sessions[row.ID] == replacement, m.ingestTokens[row.ID]
	m.mu.Unlock()
	if !same || token != "replacement-native-token" {
		t.Fatal("stale thread operation retired replacement slot/credentials")
	}
}

func TestManagerNativeThreadResumeUsesSameDurableIdentityAndNewOwnedGeneration(t *testing.T) {
	m, repo, _, ws := fixture(t)
	m.options.Isolated = true
	spec, path := nativeThreadCommand(t, ws, "")
	m.providers.Reload(map[string]any{"codex": map[string]any{"cmd": spec.Program, "args": []string{}}})
	m.options.PreSpawnHook = PreSpawnHookFunc(func(context.Context, workspaces.Workspace, string, string, *SpawnContext) (Injection, error) {
		return Injection{Env: append([][2]string(nil), spec.Env...)}, nil
	})
	row := createNativeManagerRow(t, m, ws, spec, `{"agent_transport":"codex_app_server"}`)
	_ = attachNativeThread(t, m, row.ID)
	a := nativeThreadLog(t, path)
	epoch := nativeThreadEpoch(t, m, row.ID)
	if e := m.Suspend(context.Background(), row.ID); e != nil {
		t.Fatal(e)
	}
	assertNativeManagerChildReaped(t, a.PID)
	if e := m.EnsureLive(context.Background(), row.ID); e != nil {
		t.Fatalf("actual native same-thread resume unavailable: %v", e)
	}
	log := nativeThreadLog(t, path)
	if log.PID == a.PID || len(log.Requests) != 1 || log.Requests[0].Method != "thread/resume" {
		t.Fatalf("resume created a TUI/new thread or reused retired process: %+v", log)
	}
	if nativeThreadEpoch(t, m, row.ID) <= epoch {
		t.Fatal("native resume reused stale external generation authority")
	}
	fresh, e := repo.Get(context.Background(), row.ID)
	if e != nil || fresh.ProviderSessionID == nil || *fresh.ProviderSessionID != nativeThreadFixtureID || m.LiveHandle(row.ID) != nil {
		t.Fatal("resume changed existing durable/native session identity")
	}
}

func TestManagerNativeThreadEpochCannotBeReusedAfterManagerReconstruction(t *testing.T) {
	m, repo, _, ws := fixture(t)
	m.options.Isolated = true
	spec, _ := nativeThreadCommand(t, ws, "")
	m.providers.Reload(map[string]any{"codex": map[string]any{"cmd": spec.Program, "args": []string{}}})
	m.options.PreSpawnHook = PreSpawnHookFunc(func(context.Context, workspaces.Workspace, string, string, *SpawnContext) (Injection, error) {
		return Injection{Env: append([][2]string(nil), spec.Env...)}, nil
	})
	row := createNativeManagerRow(t, m, ws, spec, `{"agent_transport":"codex_app_server"}`)
	_ = attachNativeThread(t, m, row.ID)
	epoch := nativeThreadEpoch(t, m, row.ID)
	if _, _, e := m.ShutdownForRestart(context.Background()); e != nil {
		t.Fatal(e)
	}
	next := New(repo, m.events, m.providers, m.options)
	t.Cleanup(func() { _, _ = next.ShutdownAndRetire(context.Background()) })
	if e := next.EnsureLive(context.Background(), row.ID); e != nil {
		t.Fatal(e)
	}
	if nativeThreadEpoch(t, next, row.ID) <= epoch {
		t.Fatal("manager reconstruction reused a native generation accepted by an old client")
	}
	api := requireNativeThreadController(t, next)
	_, e := api.HumanAttachNativeThreadChecked(context.Background(), row.ID, "owner", false, epoch, func(context.Context) error { return nil })
	nativeThreadErrorKind(t, e, core.Conflict)
}

func TestManagerNativeThreadResumeMismatchNeverRebindsDurableIdentity(t *testing.T) {
	m, repo, _, ws := fixture(t)
	m.options.Isolated = true
	spec, path := nativeThreadCommand(t, ws, "wrong-resume")
	m.providers.Reload(map[string]any{"codex": map[string]any{"cmd": spec.Program, "args": []string{}}})
	m.options.PreSpawnHook = PreSpawnHookFunc(func(context.Context, workspaces.Workspace, string, string, *SpawnContext) (Injection, error) {
		return Injection{Env: append([][2]string(nil), spec.Env...)}, nil
	})
	row := createNativeManagerRow(t, m, ws, spec, `{"agent_transport":"codex_app_server"}`)
	_ = attachNativeThread(t, m, row.ID)
	if e := m.Suspend(context.Background(), row.ID); e != nil {
		t.Fatal(e)
	}
	if e := m.EnsureLive(context.Background(), row.ID); e == nil {
		t.Fatal("resume accepted another provider thread identity")
	}
	a := nativeThreadLog(t, path)
	assertNativeManagerChildReaped(t, a.PID)
	fresh, e := repo.Get(context.Background(), row.ID)
	if e != nil || fresh.ProviderSessionID == nil || *fresh.ProviderSessionID != nativeThreadFixtureID || m.IsLive(row.ID) || m.LiveHandle(row.ID) != nil {
		t.Fatal("mismatched resume rebound original row or silently launched PTY")
	}
}
