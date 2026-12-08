package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"otto/internal/assistantrepo"
	"otto/internal/contextengine"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/meta"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/sessiontranscript"
	"otto/internal/state"
	"otto/internal/transcript"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func threadsFixture(t *testing.T) (*Threads, *assistantrepo.Repo, *state.Store, string, *events.Bus) {
	t.Helper()
	ctx := context.Background()
	data, home := t.TempDir(), t.TempDir()
	t.Logf("private fixture test_pid=%d started_utc=%s HOME=%q DataDir=%q", os.Getpid(), time.Now().UTC().Format(time.RFC3339Nano), home, data)
	store, e := assistantFeatureFixtures.Clone(ctx, data)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { store.Close() })
	owner, e := identity.New(store).Create(ctx, "private-assistant", "unused-fixture-hash", "Assistant", true)
	if e != nil {
		t.Fatal(e)
	}
	bus, _ := events.NewBus(64)
	t.Cleanup(bus.Close)
	forbiddenProgram := filepath.Join(data, "never-execute-provider")
	overrides := map[string]meta.ProviderOverride{}
	for _, name := range []string{"claude", "codex", "agy", "shell"} {
		overrides[name] = meta.ProviderOverride{Cmd: forbiddenProgram, Args: []string{}, ResumeArgs: []string{}}
	}
	registry := meta.NewRegistry(overrides, meta.Host{LookupEnv: func(key string) (string, bool) {
		if key == "HOME" || key == "USERPROFILE" {
			return home, true
		}
		if key == "SHELL" {
			return forbiddenProgram, true
		}
		if key == "PATH" {
			return "", true
		}
		return "", false
	}, ResolvesOnPath: func(string) bool { return false }})
	manager := sessionmanager.New(sessionsrepo.New(store), bus, registry, sessionmanager.Options{Home: home, DataDir: data, Isolated: true, IngestBase: "http://127.0.0.1:0", PreSpawnHook: sessionmanager.PreSpawnHookFunc(func(context.Context, workspaces.Workspace, string, string, *sessionmanager.SpawnContext) (sessionmanager.Injection, error) {
		panic("nonprocess fixture reached native creation boundary")
	})})
	contexts, e := contextengine.New(contextengine.Options{Library: contextengine.NewLibrary(t.TempDir()), ContextRoot: filepath.Join(home, "context"), Env: func(string) (string, bool) { return "", false }})
	if e != nil {
		t.Fatal(e)
	}
	resolver, e := sessiontranscript.New(sessiontranscript.Options{Manager: manager, Sessions: sessionsrepo.New(store), Roots: transcript.RootsEnv{Explicit: filepath.Join(home, "claude") + ":" + filepath.Join(home, "codex"), Isolated: true}})
	if e != nil {
		t.Fatal(e)
	}
	s, e := NewThreads(ctx, ThreadOptions{Store: store, Manager: manager, Events: bus, Contexts: contexts, Transcripts: resolver, DataDir: data})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if e := s.Close(ctx); e != nil {
			t.Error(e)
		}
	})
	return s, assistantrepo.New(store), store, owner.ID, bus
}
func TestThreadServiceRoutesSettingsAndCloseFence(t *testing.T) {
	s, r, _, owner, _ := threadsFixture(t)
	ctx := context.Background()
	th, e := r.CreateThread(ctx, assistantrepo.NewThread{OwnerUserID: owner, Title: "Private", Provider: "claude"})
	if e != nil {
		t.Fatal(e)
	}
	cfg, limits := s.LoadSettings(ctx, owner)
	if cfg.Targets.Chat.Provider != "claude" || len(limits) != 0 {
		t.Fatal(cfg, limits)
	}
	cfg.AutoFailover = true
	cfg.MemoryApproval = true
	cfg.Targets.Code = RouteTarget{Provider: "grok"}
	if e = s.SaveSettings(ctx, owner, cfg); e != nil {
		t.Fatal(e)
	}
	cfg, _ = s.LoadSettings(ctx, owner)
	if !cfg.AutoFailover || !cfg.MemoryApproval || cfg.Targets.Code.Provider != "grok" {
		t.Fatal(cfg)
	}
	d, e := s.Preview(ctx, owner, "fix python bug", &th.ID, false)
	if e != nil || d.Provider != "grok" {
		t.Fatal(d, e)
	}
	_, e = s.Preview(ctx, "other-owner", "x", &th.ID, false)
	var problem core.Error
	if !errors.As(e, &problem) || problem.Kind != core.NotFound {
		t.Fatal(e)
	}
	if e = s.Close(ctx); e != nil {
		t.Fatal(e)
	}
	_, e = s.Send(ctx, owner, th.ID, SendReq{Text: "hello"}, nil)
	if e == nil {
		t.Fatal("closed accepted")
	}
}
func TestThreadServiceRecordsActualStartFailureAndReleasesClaim(t *testing.T) {
	s, r, _, owner, bus := threadsFixture(t)
	ctx := context.Background()
	th, e := r.CreateThread(ctx, assistantrepo.NewThread{OwnerUserID: owner, Title: "Private", Provider: "claude"})
	if e != nil {
		t.Fatal(e)
	}
	sub := bus.Subscribe()
	defer sub.Close()
	_, e = s.Send(ctx, owner, th.ID, SendReq{Text: "hello", Origin: stringPointer("forged")}, nil)
	if e == nil {
		t.Fatal("bad origin")
	}
	resp, e := s.Send(ctx, owner, th.ID, SendReq{Text: "@unknown hello"}, nil)
	if e != nil || resp.Turn.Role != "user" || resp.Thread.Status != "working" {
		t.Fatal(resp, e)
	}
	deadline := time.After(3 * time.Second)
	for IsInFlight(th.ID) {
		select {
		case <-deadline:
			t.Fatal("driver failed to settle")
		default:
			time.Sleep(time.Millisecond)
		}
	}
	rows, e := r.ListTurns(ctx, th.ID, nil, 10)
	if e != nil || len(rows) != 2 || rows[1].Role != "system" || !strings.Contains(rows[1].Text, "Couldn't start") {
		t.Fatal(rows, e)
	}
	evt, e := sub.TryRecv()
	if e != nil {
		t.Fatal(e)
	}
	turn, ok := evt.(events.AssistantTurn)
	if !ok || turn.UserID != owner || turn.Thread == nil {
		t.Fatal(evt)
	}
	var fresh assistantrepo.Thread
	if json.Unmarshal(*turn.Thread, &fresh) != nil || fresh.Status != "working" {
		t.Fatal("owner event missing claimed status")
	}
}
func TestThreadIndexActualPrivateTranscriptIdentityAndMissing(t *testing.T) {
	s, r, store, owner, _ := threadsFixture(t)
	ctx := context.Background()
	ws, e := workspaces.New(store).Create(ctx, "private transcript", t.TempDir(), owner)
	if e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(t.TempDir(), "native.jsonl")
	record := func(text string) string {
		return `{"type":"assistant","requestId":"fixture-request","uuid":"fixture-native-id","message":{"id":"fixture-message","role":"assistant","model":"fixture-model","content":[{"type":"text","text":"` + text + `"}]}}` + "\n"
	}
	os.WriteFile(path, []byte(record("first")), 0600)
	metadata, _ := json.Marshal(map[string]string{"e2e_transcript_path": path})
	session, e := sessionsrepo.New(store).Create(ctx, sessionsrepo.NewSession{WorkspaceID: ws.ID, Kind: sessionmodel.Agent, Provider: "claude", Title: "private", CWD: ws.RootPath, CreatedBy: owner, Meta: metadata})
	if e != nil {
		t.Fatal(e)
	}
	th, e := r.CreateThread(ctx, assistantrepo.NewThread{OwnerUserID: owner, Provider: "claude"})
	if e != nil {
		t.Fatal(e)
	}
	ix := ReplyIndex{}
	if n := s.IndexReplies(ctx, owner, th.ID, session, &ix); n != 1 {
		t.Fatal("real fold", n)
	}
	rows, _ := r.ListTurns(ctx, th.ID, nil, 10)
	id := rows[0].ID
	if n := s.IndexReplies(ctx, owner, th.ID, session, &ix); n != 0 {
		t.Fatal("unchanged", n)
	}
	os.WriteFile(path, []byte(record("first")+record("with growth")), 0600)
	if n := s.IndexReplies(ctx, owner, th.ID, session, &ix); n != 1 {
		t.Fatal("growth", n)
	}
	rows, _ = r.ListTurns(ctx, th.ID, nil, 10)
	if len(rows) != 1 || rows[0].ID != id || rows[0].Text != "first\n\nwith growth" {
		t.Fatal(rows)
	}
	os.Remove(path)
	if n := s.IndexReplies(ctx, owner, th.ID, session, &ix); n != 0 {
		t.Fatal("missing transcript", n)
	}
}

func TestThreadLimitOpensSingleRealNeedsYouAndPublishesOwnerState(t *testing.T) {
	s, r, _, owner, bus := threadsFixture(t)
	ctx := context.Background()
	th, e := r.CreateThread(ctx, assistantrepo.NewThread{OwnerUserID: owner, Provider: "claude"})
	if e != nil {
		t.Fatal(e)
	}
	sub := bus.Subscribe()
	defer sub.Close()
	admitted, release, e := s.begin(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer release()
	for i := 0; i < 2; i++ {
		s.onLimit(admitted, owner, th.ID, RouteTarget{Provider: "claude"}, LimitHit{Message: "Usage limit reached"}, "pty")
	}
	tasks, e := r.NeedsYou(ctx, owner)
	if e != nil || len(tasks) != 1 || tasks[0].Kind != "limit" || tasks[0].ThreadID == nil || *tasks[0].ThreadID != th.ID {
		t.Fatal(tasks, e)
	}
	_, limits := s.LoadSettings(ctx, owner)
	if len(limits) != 1 || limits[0].Provider != "claude" || !limits[0].Limited {
		t.Fatal(limits)
	}
	seen := false
	for {
		evt, e := sub.TryRecv()
		if e != nil {
			break
		}
		if event, ok := evt.(events.AssistantLimit); ok {
			if event.UserID != owner || event.AutoSwitched || event.Suggestion == nil {
				t.Fatal(event)
			}
			seen = true
		}
	}
	if !seen {
		t.Fatal("missing actual limit event")
	}
}
func TestThreadStoredRoutingStrictDefaultsAndSourceTextErrors(t *testing.T) {
	s, r, _, owner, _ := threadsFixture(t)
	ctx := context.Background()
	for _, rules := range []string{`{"targets":null}`, `{"targets":{"chat":{"provider":"grok"}}}`, `{"extra_keywords":{"code":null}}`} {
		if e := r.PutRouting(ctx, owner, json.RawMessage(rules), true, false); e != nil {
			t.Fatal(e)
		}
		cfg, _ := s.LoadSettings(ctx, owner)
		if cfg.Targets.Chat.Provider != "claude" || cfg.Targets.Code.Provider != "codex" || !cfg.AutoFailover {
			t.Fatalf("stored invalid rules must wholly default %#v", cfg)
		}
	}
	if e := r.PutRouting(ctx, owner, json.RawMessage(`{"Targets":null,"extra_keywords":{"Code":["unrecognized"],"hard":["precise"]}}`), false, false); e != nil {
		t.Fatal(e)
	}
	cfg, _ := s.LoadSettings(ctx, owner)
	if len(cfg.ExtraKeywords.Code) != 0 || len(cfg.ExtraKeywords.Hard) != 1 {
		t.Fatal(cfg)
	}
	th, e := r.CreateThread(ctx, assistantrepo.NewThread{OwnerUserID: owner, Provider: "claude"})
	if e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		text   string
		kind   core.Kind
		detail string
	}{{"   ", core.Invalid, "text is required"}, {strings.Repeat("x", MaxTurnBytes+1), core.PayloadTooLarge, "text exceeds 32 KiB"}} {
		_, e = s.Send(ctx, owner, th.ID, SendReq{Text: tc.text}, nil)
		var d core.Error
		if !errors.As(e, &d) || d.Kind != tc.kind || d.Detail != tc.detail {
			t.Fatal(e)
		}
	}
}
func TestThreadCloseJoinsAcceptedWorkerAndFencesAdmission(t *testing.T) {
	s, _, _, _, _ := threadsFixture(t)
	ctx := context.Background()
	_, release, e := s.begin(ctx)
	if e != nil {
		t.Fatal(e)
	}
	blocked, started := make(chan struct{}), make(chan struct{})
	s.accepted(func() { close(started); <-s.ctx.Done(); <-blocked })
	release()
	<-started
	short, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	if e = s.Close(short); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal("false joined", e)
	}
	if _, _, e = s.begin(ctx); e == nil {
		t.Fatal("late admission")
	}
	close(blocked)
	if e = s.Close(ctx); e != nil {
		t.Fatal(e)
	}
}

func TestThreadPanickedOwnedTaskReleasesAdmission(t *testing.T) {
	s, _, _, _, _ := threadsFixture(t)
	_, release, e := s.begin(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	s.accepted(func() { panic("private-ownership-fixture") })
	release()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if e = s.Close(ctx); e != nil {
		t.Fatal(e)
	}
}
