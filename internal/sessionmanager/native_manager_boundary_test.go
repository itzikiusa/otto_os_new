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
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"otto/internal/accountsrepo"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/pty"
	"otto/internal/sessionmodel"
	"otto/internal/workspaces"
)

type nativeManagerAudit struct {
	PID                      int    `json:"pid"`
	Stage                    string `json:"stage"`
	CWD                      string `json:"cwd"`
	Home                     string `json:"home"`
	CodexHome                string `json:"codex_home"`
	SessionID                string `json:"session_id"`
	HasIngestToken           bool   `json:"has_ingest_token"`
	HasAlternativeCredential bool   `json:"has_alternative_credential"`
	Probe                    string `json:"probe"`
}

type nativeManagerWire struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

// An independently owned real stdio peer, not an installed CLI or a substitute
// for native Codex acceptance. No thread/turn is created in this boundary.
func TestNativeManagerStdioPeerProcess(t *testing.T) {
	if os.Getenv("OTTO_NATIVE_MANAGER_HELPER") != "1" {
		return
	}
	// A failing/partial future manager cannot leave this fixture alive forever.
	time.AfterFunc(20*time.Second, func() { os.Exit(74) })
	if err := runNativeManagerStdioPeer(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(73)
	}
	os.Exit(0)
}

func runNativeManagerStdioPeer() error {
	path := os.Getenv("OTTO_NATIVE_MANAGER_AUDIT")
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	audit := nativeManagerAudit{PID: os.Getpid(), Stage: "started", CWD: cwd, Home: os.Getenv("HOME"), CodexHome: os.Getenv("CODEX_HOME"), SessionID: os.Getenv("OTTO_SESSION_ID"), HasIngestToken: os.Getenv("OTTO_INGEST_TOKEN") != ""}
	for _, key := range []string{"OPENAI_API_KEY", "CODEX_API_KEY", "CODEX_ACCESS_TOKEN", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN"} {
		if os.Getenv(key) != "" {
			audit.HasAlternativeCredential = true
		}
	}
	var mu sync.Mutex
	persist := func(stage, probe string) error {
		mu.Lock()
		defer mu.Unlock()
		if stage != "" {
			audit.Stage = stage
		}
		if probe != "" {
			audit.Probe = probe
		}
		b, e := json.Marshal(audit)
		if e != nil {
			return e
		}
		if e = os.WriteFile(path+".tmp", b, 0600); e != nil {
			return e
		}
		return os.Rename(path+".tmp", path)
	}
	if err := persist("started", ""); err != nil {
		return err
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
	first, err := read()
	if err != nil {
		return err
	}
	if first.Method != "initialize" || len(first.ID) == 0 {
		return errors.New("manager did not open actual stdio protocol")
	}
	var identity struct {
		ClientInfo struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"clientInfo"`
	}
	if json.Unmarshal(first.Params, &identity) != nil || identity.ClientInfo.Name != "otto" || identity.ClientInfo.Version == "" {
		return errors.New("manager did not declare its real integration identity")
	}
	if err := persist("initialize-seen", ""); err != nil {
		return err
	}
	if os.Getenv("OTTO_NATIVE_MANAGER_MODE") == "stall-initialize" {
		_, err = io.Copy(io.Discard, r)
		return err
	}
	if err := json.NewEncoder(os.Stdout).Encode(map[string]any{"id": first.ID, "result": map[string]any{"userAgent": "manager-native-fixture"}}); err != nil {
		return err
	}
	second, err := read()
	if err != nil {
		return err
	}
	if second.Method != "initialized" || len(second.ID) != 0 {
		return errors.New("manager did not finish actual initialized notification")
	}
	if err := persist("initialized", ""); err != nil {
		return err
	}
	go func() {
		tick := time.NewTicker(5 * time.Millisecond)
		defer tick.Stop()
		for range tick.C {
			if _, e := os.Stat(path + ".exit"); e == nil {
				os.Exit(0)
			}
			if b, e := os.ReadFile(path + ".probe"); e == nil {
				_ = persist("", string(b))
			}
		}
	}()
	for {
		m, e := read()
		if errors.Is(e, io.EOF) {
			return nil
		}
		if e != nil {
			return e
		}
		// A metadata read is allowed during bootstrap; no thread or turn in
		// this first manager boundary may be fabricated or started silently.
		if m.Method != "config/read" {
			return fmt.Errorf("unexpected input before native thread integration: %s", m.Method)
		}
		if err := json.NewEncoder(os.Stdout).Encode(map[string]any{"id": m.ID, "result": map[string]any{"config": map[string]any{"fixture": true}}}); err != nil {
			return err
		}
	}
}

func nativeManagerCommand(t *testing.T, ws workspaces.Workspace, mode string) (pty.CommandSpec, string) {
	t.Helper()
	root := t.TempDir()
	wrapper := filepath.Join(root, "native peer launcher")
	audit := filepath.Join(root, "audit.json")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$OTTO_NATIVE_MANAGER_ARGS\"\nexec \"$OTTO_NATIVE_MANAGER_EXE\" '-test.run=^TestNativeManagerStdioPeerProcess$'\n"
	if err := os.WriteFile(wrapper, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return pty.CommandSpec{Program: wrapper, Args: []string{"app-server", "--listen", "stdio://"}, CWD: &ws.RootPath, Env: [][2]string{{"OTTO_NATIVE_MANAGER_HELPER", "1"}, {"OTTO_NATIVE_MANAGER_EXE", exe}, {"OTTO_NATIVE_MANAGER_AUDIT", audit}, {"OTTO_NATIVE_MANAGER_ARGS", audit + ".args"}, {"OTTO_NATIVE_MANAGER_MODE", mode}}}, audit
}

func readNativeManagerAudit(path string) (nativeManagerAudit, error) {
	b, e := os.ReadFile(path)
	if e != nil {
		return nativeManagerAudit{}, e
	}
	var a nativeManagerAudit
	e = json.Unmarshal(b, &a)
	return a, e
}
func readyNativeManagerAudit(t *testing.T, path string) nativeManagerAudit {
	t.Helper()
	var a nativeManagerAudit
	eventually(t, "real stdio initialization did not finish", func() bool {
		var e error
		a, e = readNativeManagerAudit(path)
		return e == nil && a.Stage == "initialized"
	})
	return a
}
func assertNativeManagerChildReaped(t *testing.T, pid int) {
	t.Helper()
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("manager returned before native child reap: pid=%d err=%v", pid, err)
	}
}
func requireNativeManagerProcess(t *testing.T, m *Manager, row sessionmodel.Session, audit string) nativeManagerAudit {
	t.Helper()
	if m.LiveHandle(row.ID) != nil {
		t.Fatal("opted-in native Codex was routed through a PTY instead of the admitted stdio Client")
	}
	if !m.IsLive(row.ID) || m.LiveCount() != 1 {
		t.Fatalf("real native process is not owned/countable by manager: live=%v count=%d", m.IsLive(row.ID), m.LiveCount())
	}
	return readyNativeManagerAudit(t, audit)
}
func createNativeManagerRow(t *testing.T, m *Manager, ws workspaces.Workspace, spec pty.CommandSpec, raw string) sessionmodel.Session {
	t.Helper()
	provider, title := "codex", "Native boundary fixture"
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	row, err := m.Create(ctx, ws, "owner", CreateRequest{Kind: sessionmodel.Agent, Provider: &provider, Title: &title, Meta: json.RawMessage(raw)}, &spec)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.KillSession(context.Background(), row.ID) })
	return row
}

func TestManagerNativeCreateOwnsRealStdioUnderExistingSessionAndEvents(t *testing.T) {
	m, repo, sub, ws := fixture(t)
	m.options.Isolated = true
	spec, path := nativeManagerCommand(t, ws, "")
	row := createNativeManagerRow(t, m, ws, spec, `{"agent_transport":"codex_app_server"}`)
	a := requireNativeManagerProcess(t, m, row, path)
	if row.Kind != sessionmodel.Agent || row.Provider != "codex" || row.WorkspaceID != ws.ID || row.CreatedBy != "owner" || row.CWD != ws.RootPath {
		t.Fatalf("native launch changed existing session domain: %+v", row)
	}
	if a.CWD != ws.RootPath || a.Home != m.options.Home || a.SessionID != row.ID || !a.HasIngestToken {
		t.Fatalf("native branch bypassed normal prepared launch identity: %+v", a)
	}
	if row.ProviderSessionID != nil {
		t.Fatal("manager fabricated a native thread identity before thread/start integration")
	}
	fresh, err := repo.Get(context.Background(), row.ID)
	if err != nil {
		t.Fatal(err)
	}
	if fresh.ID != row.ID || fresh.Status != sessionmodel.Running || stringField(metadata(fresh.Meta), "agent_transport") != "codex_app_server" {
		t.Fatalf("native transport was not persisted on original row: %+v", fresh)
	}
	live, err := m.LiveAgentSessions(context.Background(), ws.ID)
	if err != nil || len(live) != 1 || live[0].ID != row.ID {
		t.Fatalf("native agent disappeared from existing live listing: %+v %v", live, err)
	}
	for i := 0; i < 3; i++ {
		if err := m.EnsureLive(context.Background(), row.ID); err != nil {
			t.Fatal(err)
		}
	}
	if current := readyNativeManagerAudit(t, path); current.PID != a.PID || m.LiveCount() != 1 || m.LiveHandle(row.ID) != nil {
		t.Fatal("EnsureLive attached a duplicate process/PTY to an already-live native session")
	}
	// Until a real native thread is attached, existing byte/submit APIs must
	// refuse input; treating the native process as an interactive terminal is wrong.
	if err := m.HumanSubmitText(context.Background(), row.ID, "owner", false, "must not reach a PTY"); err == nil {
		t.Fatal("native-without-thread accepted terminal prompt input")
	}
	created := 0
	for {
		event, e := sub.TryRecv()
		if errors.Is(e, events.ErrEmpty) {
			break
		}
		if e != nil {
			t.Fatal(e)
		}
		if v, ok := event.(events.SessionCreated); ok && v.Session.ID == row.ID {
			created++
			if v.Session.WorkspaceID != ws.ID || v.Session.CreatedBy != "owner" {
				t.Fatal("native created event lost owner scope")
			}
		}
	}
	if created != 1 {
		t.Fatalf("native branch did not publish exactly one existing SessionCreated: %d", created)
	}
	if err := m.KillSession(context.Background(), row.ID); err != nil {
		t.Fatal(err)
	}
	assertNativeManagerChildReaped(t, a.PID)
}

func TestManagerNativeProcessLifetimeOutlivesCompletedCreateRequest(t *testing.T) {
	m, _, _, ws := fixture(t)
	m.options.Isolated = true
	spec, path := nativeManagerCommand(t, ws, "")
	provider, title := "codex", "Native request owner"
	ctx, cancel := context.WithCancel(context.Background())
	row, err := m.Create(ctx, ws, "owner", CreateRequest{Kind: sessionmodel.Agent, Provider: &provider, Title: &title, Meta: json.RawMessage(`{"agent_transport":"codex_app_server"}`)}, &spec)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); _ = m.KillSession(context.Background(), row.ID) })
	a := requireNativeManagerProcess(t, m, row, path)
	cancel()
	// One complete native shutdown grace passes before a positive peer probe:
	// request cancellation must not remain the accepted process owner.
	timer := time.NewTimer(350 * time.Millisecond)
	defer timer.Stop()
	<-timer.C
	if err := os.WriteFile(path+".probe", []byte("after-create-request-cancel"), 0600); err != nil {
		t.Fatal(err)
	}
	eventually(t, "accepted native process died with completed create request", func() bool {
		now, e := readNativeManagerAudit(path)
		return e == nil && now.Probe == "after-create-request-cancel"
	})
	if !m.IsLive(row.ID) || m.LiveHandle(row.ID) != nil {
		t.Fatal("accepted native ownership reverted after request cancellation")
	}
	if err := m.KillSession(context.Background(), row.ID); err != nil {
		t.Fatal(err)
	}
	assertNativeManagerChildReaped(t, a.PID)
}

func TestManagerNativeNamedAccountUsesActualPreparedHomeContextAndCredentialRemoval(t *testing.T) {
	clearAccountRoutes(t)
	m, repo, _, ws := fixture(t)
	m.options.Isolated = true
	m.options.ProviderAccounts = accountsrepo.New(repo.Pool())
	m.options.ProviderAccountsRoot = filepath.Join(m.options.DataDir, "provider-accounts")
	account, err := m.options.ProviderAccounts.Create(context.Background(), "owner", "codex", "Native private account")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("OPENAI_API_KEY", "synthetic-parent-must-not-reach-native")
	var scope *SpawnContext
	m.options.PreSpawnHook = PreSpawnHookFunc(func(_ context.Context, _ workspaces.Workspace, _, _ string, s *SpawnContext) (Injection, error) {
		scope = s
		return Injection{Env: [][2]string{{"CODEX_HOME", "wrong-hook-home"}, {"OPENAI_API_KEY", "wrong-hook-key"}}}, nil
	})
	spec, path := nativeManagerCommand(t, ws, "")
	raw, _ := json.Marshal(map[string]string{"agent_transport": "codex_app_server", "account_id": account.ID})
	row := createNativeManagerRow(t, m, ws, spec, string(raw))
	a := requireNativeManagerProcess(t, m, row, path)
	home := filepath.Join(m.options.ProviderAccountsRoot, account.ID)
	if a.CodexHome != home || a.HasAlternativeCredential {
		t.Fatalf("native bypassed account home/removal: %+v", a)
	}
	if scope == nil || scope.Namespace != row.ID || scope.ProviderHome == nil || *scope.ProviderHome != home {
		t.Fatalf("native context was not scoped to original account/session: %+v", scope)
	}
	if stringField(metadata(row.Meta), "account_label") != account.Label {
		t.Fatal("native session did not persist actual account label")
	}
	args, err := os.ReadFile(path + ".args")
	if err != nil {
		t.Fatal(err)
	}
	text := string(args)
	for _, want := range []string{`forced_login_method="chatgpt"`, `cli_auth_credentials_store="keyring"`, "app-server\n--listen\nstdio://\n"} {
		if !strings.Contains(text, want) {
			t.Fatalf("prepared account/native argv lost %q", want)
		}
	}
	if strings.Contains(text, "--search") || strings.Contains(text, "--dangerously-bypass") {
		t.Fatal("native pipeline blindly copied interactive PTY flags")
	}
	if err := m.KillSession(context.Background(), row.ID); err != nil {
		t.Fatal(err)
	}
	assertNativeManagerChildReaped(t, a.PID)
}

func TestManagerNativeTransportValidationPrecedesPersistenceAndSpawn(t *testing.T) {
	for _, tc := range []struct{ name, provider, raw string }{
		{"wrong-provider", "claude", `{"agent_transport":"codex_app_server"}`},
		{"malformed", "codex", `{"agent_transport":42}`},
		{"unknown", "codex", `{"agent_transport":"not-a-transport"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, repo, _, ws := fixture(t)
			m.options.Isolated = true
			spec, path := nativeManagerCommand(t, ws, "")
			provider := tc.provider
			_, err := m.Create(context.Background(), ws, "owner", CreateRequest{Kind: sessionmodel.Agent, Provider: &provider, Meta: json.RawMessage(tc.raw)}, &spec)
			var typed core.Error
			if !errors.As(err, &typed) || typed.Kind != core.Invalid {
				t.Fatalf("native selection was not refused before launch: %v", err)
			}
			rows, e := repo.ListByWorkspace(context.Background(), ws.ID)
			if e != nil || len(rows) != 0 || m.LiveCount() != 0 {
				t.Fatalf("invalid native request persisted/spawned: %+v %v", rows, e)
			}
			if _, e := os.Stat(path); !os.IsNotExist(e) {
				t.Fatal("invalid transport started the peer")
			}
		})
	}
}

func TestManagerNativeCreateCancellationJoinsAndRollsBackBeforePublication(t *testing.T) {
	m, repo, sub, ws := fixture(t)
	m.options.Isolated = true
	spec, path := nativeManagerCommand(t, ws, "stall-initialize")
	provider, title := "codex", "Canceled native launch"
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type outcome struct {
		row sessionmodel.Session
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		row, e := m.Create(ctx, ws, "owner", CreateRequest{Kind: sessionmodel.Agent, Provider: &provider, Title: &title, Meta: json.RawMessage(`{"agent_transport":"codex_app_server"}`)}, &spec)
		done <- outcome{row, e}
	}()
	var a nativeManagerAudit
	eventually(t, "manager never attempted real stdio initialization", func() bool {
		var e error
		a, e = readNativeManagerAudit(path)
		return e == nil && a.Stage == "initialize-seen"
	})
	cancel()
	select {
	case got := <-done:
		if !errors.Is(got.err, context.Canceled) {
			t.Fatalf("native startup cancellation not returned: %v", got.err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("native canceled create did not join")
	}
	assertNativeManagerChildReaped(t, a.PID)
	rows, e := repo.ListByWorkspace(context.Background(), ws.ID)
	if e != nil || len(rows) != 0 || m.LiveCount() != 0 {
		t.Fatalf("canceled native launch retained session/process: %+v %v", rows, e)
	}
	m.mu.Lock()
	slots, tokens := len(m.sessions), len(m.ingestTokens)
	m.mu.Unlock()
	if slots != 0 || tokens != 0 {
		t.Fatalf("failed native admission retained registry/credentials: slots=%d tokens=%d", slots, tokens)
	}
	for {
		event, e := sub.TryRecv()
		if errors.Is(e, events.ErrEmpty) {
			break
		}
		if e != nil {
			t.Fatal(e)
		}
		if _, ok := event.(events.SessionCreated); ok {
			t.Fatal("canceled native startup published success")
		}
	}
}

func TestManagerNativeLifecycleAPIsJoinActualOwnedProcess(t *testing.T) {
	for _, operation := range []string{"kill", "archive", "remove", "suspend", "shutdown"} {
		t.Run(operation, func(t *testing.T) {
			m, repo, _, ws := fixture(t)
			m.options.Isolated = true
			spec, path := nativeManagerCommand(t, ws, "")
			row := createNativeManagerRow(t, m, ws, spec, `{"agent_transport":"codex_app_server"}`)
			a := requireNativeManagerProcess(t, m, row, path)
			var err error
			switch operation {
			case "kill":
				err = m.KillSession(context.Background(), row.ID)
			case "archive":
				_, err = m.Archive(context.Background(), row.ID)
			case "remove":
				err = m.Remove(context.Background(), row.ID)
			case "suspend":
				err = m.Suspend(context.Background(), row.ID)
			case "shutdown":
				var count int
				count, err = m.ShutdownAndRetire(context.Background())
				if count != 1 {
					t.Fatalf("native process omitted from shutdown count: %d", count)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			assertNativeManagerChildReaped(t, a.PID)
			if m.IsLive(row.ID) || m.LiveCount() != 0 {
				t.Fatal("retired native process still registered live")
			}
			fresh, e := repo.Get(context.Background(), row.ID)
			if operation == "remove" {
				var typed core.Error
				if !errors.As(e, &typed) || typed.Kind != core.NotFound {
					t.Fatalf("native remove did not remove original session: %v", e)
				}
			} else {
				if e != nil {
					t.Fatal(e)
				}
				want := sessionmodel.Exited
				if operation == "suspend" {
					want = sessionmodel.Reconnectable
				}
				if fresh.Status != want {
					t.Fatalf("native lifecycle status=%s want=%s", fresh.Status, want)
				}
			}
		})
	}
}

func TestManagerNativeExitCannotMutateReplacementSlotStatusOrCredentials(t *testing.T) {
	m, repo, sub, ws := fixture(t)
	m.options.Isolated = true
	spec, path := nativeManagerCommand(t, ws, "")
	row := createNativeManagerRow(t, m, ws, spec, `{"agent_transport":"codex_app_server"}`)
	a := requireNativeManagerProcess(t, m, row, path)
	// This is a replacement-owner boundary test, not a fabricated native client.
	m.mu.Lock()
	old := m.sessions[row.ID]
	replacement := newSessionState(row.ID)
	replacement.durable = true
	m.sessions[row.ID] = replacement
	m.ingestTokens[row.ID] = "replacement-generation-token"
	m.mu.Unlock()
	if old == nil || old == replacement {
		t.Fatal("fixture did not replace actual registered slot")
	}
	if err := repo.UpdateStatus(context.Background(), row.ID, sessionmodel.Working); err != nil {
		t.Fatal(err)
	}
	for {
		_, e := sub.TryRecv()
		if errors.Is(e, events.ErrEmpty) {
			break
		}
		if e != nil {
			t.Fatal(e)
		}
	}
	if err := os.WriteFile(path+".exit", []byte("exit-old-owner"), 0600); err != nil {
		t.Fatal(err)
	}
	joined := make(chan struct{})
	go func() { m.observerTasks.Wait(); close(joined) }()
	select {
	case <-joined:
	case <-time.After(3 * time.Second):
		t.Fatal("old native observer did not join")
	}
	assertNativeManagerChildReaped(t, a.PID)
	fresh, e := repo.Get(context.Background(), row.ID)
	if e != nil || fresh.Status != sessionmodel.Working {
		t.Fatalf("old native exit changed replacement session: %+v %v", fresh, e)
	}
	m.mu.Lock()
	same, token := m.sessions[row.ID] == replacement, m.ingestTokens[row.ID]
	m.mu.Unlock()
	if !same || token != "replacement-generation-token" {
		t.Fatal("old native observer retired replacement owner/credentials")
	}
	for {
		event, e := sub.TryRecv()
		if errors.Is(e, events.ErrEmpty) {
			break
		}
		if e != nil {
			t.Fatal(e)
		}
		if v, ok := event.(events.SessionStatus); ok && v.SessionID == row.ID && v.Status == sessionmodel.Exited {
			t.Fatal("old native exit published status for replacement owner")
		}
	}
}

func TestManagerNativeUnexpectedExitUpdatesOnlyOriginalOwnedSession(t *testing.T) {
	m, repo, sub, ws := fixture(t)
	m.options.Isolated = true
	spec, path := nativeManagerCommand(t, ws, "")
	row := createNativeManagerRow(t, m, ws, spec, `{"agent_transport":"codex_app_server"}`)
	a := requireNativeManagerProcess(t, m, row, path)
	if err := os.WriteFile(path+".exit", []byte("owned-exit"), 0600); err != nil {
		t.Fatal(err)
	}
	eventually(t, "native observer did not settle original session", func() bool {
		fresh, e := repo.Get(context.Background(), row.ID)
		return e == nil && fresh.Status == sessionmodel.Exited && !m.IsLive(row.ID)
	})
	joined := make(chan struct{})
	go func() { m.observerTasks.Wait(); close(joined) }()
	select {
	case <-joined:
	case <-time.After(3 * time.Second):
		t.Fatal("native exit observer not joined")
	}
	assertNativeManagerChildReaped(t, a.PID)
	found := false
	for {
		event, e := sub.TryRecv()
		if errors.Is(e, events.ErrEmpty) {
			break
		}
		if e != nil {
			t.Fatal(e)
		}
		if v, ok := event.(events.SessionStatus); ok && v.SessionID == row.ID && v.Status == sessionmodel.Exited {
			found = true
			if v.WorkspaceID != ws.ID {
				t.Fatal("native exit event leaked owner scope")
			}
		}
	}
	if !found {
		t.Fatal("native exit omitted existing SessionStatus event")
	}
}

func TestManagerNativeRejectedAccountDoesNotPersistOrStartPeer(t *testing.T) {
	clearAccountRoutes(t)
	m, repo, _, ws := fixture(t)
	m.options.Isolated = true
	m.options.ProviderAccounts = accountsrepo.New(repo.Pool())
	m.options.ProviderAccountsRoot = t.TempDir()
	account, e := m.options.ProviderAccounts.Create(context.Background(), "owner", "codex", "Owner-only native account")
	if e != nil {
		t.Fatal(e)
	}
	spec, path := nativeManagerCommand(t, ws, "")
	provider := "codex"
	raw, _ := json.Marshal(map[string]string{"agent_transport": "codex_app_server", "account_id": account.ID})
	_, e = m.Create(context.Background(), ws, "different-owner", CreateRequest{Kind: sessionmodel.Agent, Provider: &provider, Meta: raw}, &spec)
	var typed core.Error
	if !errors.As(e, &typed) || typed.Kind != core.NotFound {
		t.Fatalf("native branch bypassed owner-scoped profile lookup: %v", e)
	}
	rows, e := repo.ListByWorkspace(context.Background(), ws.ID)
	if e != nil || len(rows) != 0 || m.LiveCount() != 0 {
		t.Fatalf("rejected native account persisted/spawned: %+v %v", rows, e)
	}
	if _, e := os.Stat(path); !os.IsNotExist(e) {
		t.Fatal("rejected native account started peer")
	}
}

func TestManagerNativeBootstrapRefusesPTYRestartBeforeNativeResumeExists(t *testing.T) {
	m, _, _, ws := fixture(t)
	m.options.Isolated = true
	spec, path := nativeManagerCommand(t, ws, "")
	row := createNativeManagerRow(t, m, ws, spec, `{"agent_transport":"codex_app_server"}`)
	a := requireNativeManagerProcess(t, m, row, path)
	_, err := m.Restart(context.Background(), row.ID, &spec)
	if err == nil {
		t.Fatal("bootstrap-only native session silently used interactive PTY restart")
	}
	if !m.IsLive(row.ID) || m.LiveHandle(row.ID) != nil {
		t.Fatal("unsupported native restart retired the accepted native owner")
	}
	if now := readyNativeManagerAudit(t, path); now.PID != a.PID {
		t.Fatal("unsupported restart replaced real native process")
	}
	if err := m.KillSession(context.Background(), row.ID); err != nil {
		t.Fatal(err)
	}
	assertNativeManagerChildReaped(t, a.PID)
}

func TestManagerNativeOptInDoesNotReplaceDefaultCodexPTY(t *testing.T) {
	m, _, _, ws := fixture(t)
	m.options.Isolated = true
	provider, title := "codex", "Existing PTY fallback"
	spec := pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", "printf 'pty-fallback-ready\\n'; while IFS= read -r line; do :; done"}, CWD: &ws.RootPath, Env: [][2]string{}}
	row, err := m.Create(context.Background(), ws, "owner", CreateRequest{Kind: sessionmodel.Agent, Provider: &provider, Title: &title, Meta: json.RawMessage(`{}`)}, &spec)
	if err != nil {
		t.Fatal(err)
	}
	h := m.LiveHandle(row.ID)
	if h == nil {
		t.Fatal("default Codex session lost existing real PTY")
	}
	eventually(t, "default PTY did not produce actual output", func() bool { return strings.Contains(string(h.Scrollback(20)), "pty-fallback-ready") })
	if err := m.KillSession(context.Background(), row.ID); err != nil {
		t.Fatal(err)
	}
}

func TestManagerNativeRegisteredProviderPathUsesCanonicalStdioArguments(t *testing.T) {
	m, _, _, ws := fixture(t)
	m.options.Isolated = true
	spec, path := nativeManagerCommand(t, ws, "")
	// Use the real provider registry and normal nil-override creation route.
	// The trusted registry selects only this private executable, never Codex
	// from the developer's PATH. No user/auth/provider network is involved.
	m.providers.Reload(map[string]any{"codex": map[string]any{"cmd": spec.Program, "args": []string{}}})
	m.options.PreSpawnHook = PreSpawnHookFunc(func(context.Context, workspaces.Workspace, string, string, *SpawnContext) (Injection, error) {
		return Injection{Env: append([][2]string(nil), spec.Env...)}, nil
	})
	provider, title := "codex", "Registered native fixture"
	row, err := m.Create(context.Background(), ws, "owner", CreateRequest{Kind: sessionmodel.Agent, Provider: &provider, Title: &title, Meta: json.RawMessage(`{"agent_transport":"codex_app_server"}`)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.KillSession(context.Background(), row.ID) })
	a := requireNativeManagerProcess(t, m, row, path)
	args, err := os.ReadFile(path + ".args")
	if err != nil {
		t.Fatal(err)
	}
	if string(args) != "app-server\n--listen\nstdio://\n" {
		t.Fatalf("registered native route used interactive/missing argv: %q", args)
	}
	if err := m.KillSession(context.Background(), row.ID); err != nil {
		t.Fatal(err)
	}
	assertNativeManagerChildReaped(t, a.PID)
}

func TestManagerNativeTransportMetadataCannotBeChangedOnLiveSession(t *testing.T) {
	m, repo, _, ws := fixture(t)
	m.options.Isolated = true
	spec, path := nativeManagerCommand(t, ws, "")
	row := createNativeManagerRow(t, m, ws, spec, `{"agent_transport":"codex_app_server"}`)
	a := requireNativeManagerProcess(t, m, row, path)
	if _, err := m.UpdateMeta(context.Background(), row.ID, json.RawMessage(`{"agent_transport":"pty"}`)); err == nil {
		t.Fatal("live metadata patch silently changed transport without process authority")
	}
	fresh, err := repo.Get(context.Background(), row.ID)
	if err != nil || stringField(metadata(fresh.Meta), "agent_transport") != "codex_app_server" {
		t.Fatalf("native transport identity was not immutable: %+v %v", fresh, err)
	}
	if !m.IsLive(row.ID) || m.LiveHandle(row.ID) != nil {
		t.Fatal("rejected transport edit changed real process")
	}
	if err := m.KillSession(context.Background(), row.ID); err != nil {
		t.Fatal(err)
	}
	assertNativeManagerChildReaped(t, a.PID)
}
