package daemon

import (
	"context"
	"errors"
	"os"
	"otto/internal/agentrun"
	"otto/internal/contextengine"
	"otto/internal/events"
	"otto/internal/meta"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/transcript"
	"otto/internal/workspaces"
	"path/filepath"
	"testing"
	"time"
)

type skillsReviewFixture struct {
	base      *notificationHostFixture
	manager   *sessionmanager.Manager
	providers *meta.Registry
	options   skillsReviewHostOptions
}

func newSkillsReviewFixture(t *testing.T) *skillsReviewFixture {
	t.Helper()
	f := newNotificationHostFixture(t)
	home := t.TempDir()
	providers := meta.NewRegistry(nil, meta.Host{LookupEnv: func(string) (string, bool) { return "", false }, ResolvesOnPath: func(string) bool { return false }})
	manager := sessionmanager.New(sessionsrepo.New(f.store), f.bus, providers, sessionmanager.Options{Home: home, DataDir: f.dir, Isolated: true})
	t.Cleanup(func() { manager.ShutdownAll(context.Background()) })
	turns := agentrun.NewService(manager)
	t.Cleanup(func() { turns.Close(context.Background()) })
	orch, e := composeOrchestrator(context.Background(), BootOptions{Home: func() (string, bool) { return home, true }, ProviderHost: meta.Host{LookupEnv: func(k string) (string, bool) {
		if k == "CLAUDE_BIN" {
			return filepath.Join(home, "must-not-exist"), true
		}
		return "", false
	}}})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(orch.Close)
	codex := filepath.Join(home, "captured-codex")
	o := skillsReviewHostOptions{Database: &databaseRuntime{assistant: &databaseAssistantRuntime{turns: turns}, orchestrator: orch}, Library: contextengine.NewLibrary(filepath.Join(t.TempDir(), "outside-workspace-library")), Trust: sessionmanager.NewTrustStore(home), Home: home, CodexHome: codex, TempDir: filepath.Join(t.TempDir(), "review-temp"), Roots: transcript.RootsEnv{Explicit: filepath.Join(home, "claude") + ":" + filepath.Join(home, "codex"), Isolated: true, CodexHome: &codex}}
	return &skillsReviewFixture{f, manager, providers, o}
}
func TestSkillsReviewHostActualSharedRuntimeConstructorInertAndBorrowersLive(t *testing.T) {
	f := newSkillsReviewFixture(t)
	b := f.base
	ctx := context.Background()
	sub := b.bus.Subscribe()
	defer sub.Close()
	r, e := composeSkillsReview(ctx, b.store, f.manager, f.providers, b.bus, f.options)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close(ctx)
	if !r.UsesStore(b.store) || !r.UsesEvents(b.bus) {
		t.Fatal("foreign state/events")
	}
	for _, path := range []string{f.options.Library.Root, f.options.TempDir, filepath.Join(f.options.Home, ".claude.json"), filepath.Join(f.options.Home, ".codex", "config.toml")} {
		if _, e = os.Stat(path); !os.IsNotExist(e) {
			t.Fatal("constructor activated private files", path, e)
		}
	}
	if _, e = sub.TryRecv(); !errors.Is(e, events.ErrEmpty) {
		t.Fatal("constructor emitted event", e)
	}
	a, e := b.tokens.Authenticate(ctx, b.token)
	if e != nil {
		t.Fatal(e)
	}
	ws, e := workspaces.New(b.store).Create(ctx, "skill host", t.TempDir(), a.EffectiveUser.ID)
	if e != nil {
		t.Fatal(e)
	}
	rows, e := r.List(ctx, a.EffectiveUser, ws.ID)
	if e != nil || len(rows) != 0 {
		t.Fatal(rows, e)
	}
	if e = r.Close(ctx); e != nil {
		t.Fatal(e)
	}
	if _, e = r.List(ctx, a.EffectiveUser, ws.ID); e == nil {
		t.Fatal("closed review admitted SQL")
	}
	if e = b.store.Reader.Ping(); e != nil {
		t.Fatal("borrowed Store closed", e)
	}
	if _, e = b.bus.Publish(events.NotificationsChanged{UserID: a.EffectiveUser.ID}); e != nil {
		t.Fatal("borrowed Bus closed", e)
	}
	if !f.options.Database.assistant.turns.UsesManager(f.manager) || !f.manager.DependenciesMatch(b.store, b.bus) {
		t.Fatal("borrowed owner identity changed")
	}
}
func TestSkillsReviewHostCloseCancelsAndJoinsActualQueuedReader(t *testing.T) {
	f := newSkillsReviewFixture(t)
	b := f.base
	ctx := context.Background()
	a, e := b.tokens.Authenticate(ctx, b.token)
	if e != nil {
		t.Fatal(e)
	}
	r, e := composeSkillsReview(ctx, b.store, f.manager, f.providers, b.bus, f.options)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close(ctx)
	b.store.Reader.SetMaxOpenConns(1)
	conn, e := b.store.Reader.Conn(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer conn.Close()
	waits := b.store.Reader.Stats().WaitCount
	done := make(chan error, 1)
	go func() { _, e := r.List(ctx, a.EffectiveUser, "private-queued-workspace"); done <- e }()
	until := time.Now().Add(time.Second)
	for b.store.Reader.Stats().WaitCount == waits && time.Now().Before(until) {
		time.Sleep(time.Millisecond)
	}
	if b.store.Reader.Stats().WaitCount == waits {
		t.Fatal("real review SQL never queued")
	}
	bounded, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if e = r.Close(bounded); e != nil {
		t.Fatal("Close did not cancel/join actual SQL wait", e)
	}
	select {
	case e = <-done:
		if e == nil {
			t.Fatal("queued review completed successfully after close")
		}
	case <-time.After(time.Second):
		t.Fatal("Close returned but admitted SQL never returned")
	}
	conn.Close()
	if e = b.store.Reader.Ping(); e != nil {
		t.Fatal("borrowed reader closed", e)
	}
}
func TestSkillsReviewHostRejectsForeignBorrowersCanceledAndMarker(t *testing.T) {
	f := newSkillsReviewFixture(t)
	other := newSkillsReviewFixture(t)
	ctx := context.Background()
	for _, alter := range []func(*skillsReviewHostOptions){func(o *skillsReviewHostOptions) { o.Database = nil }, func(o *skillsReviewHostOptions) {
		copy := databaseBorrowerMetadata(o.Database)
		assistant := *copy.assistant
		assistant.turns = other.options.Database.assistant.turns
		copy.assistant = &assistant
		o.Database = copy
	}, func(o *skillsReviewHostOptions) { o.Trust = other.options.Trust }, func(o *skillsReviewHostOptions) { o.Home = other.options.Home; o.Trust = other.options.Trust }, func(o *skillsReviewHostOptions) { o.Library = nil }, func(o *skillsReviewHostOptions) { o.TempDir = "" }} {
		o := f.options
		alter(&o)
		if r, e := composeSkillsReview(ctx, f.base.store, f.manager, f.providers, f.base.bus, o); e == nil || r != nil {
			if r != nil {
				r.Close(ctx)
			}
			t.Fatal("foreign/missing dependencies accepted")
		}
	}
	if r, e := composeSkillsReview(ctx, f.base.store, other.manager, f.providers, f.base.bus, f.options); e == nil || r != nil {
		if r != nil {
			r.Close(ctx)
		}
		t.Fatal("foreign Manager accepted")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if r, e := composeSkillsReview(canceled, f.base.store, f.manager, f.providers, f.base.bus, f.options); !errors.Is(e, context.Canceled) || r != nil {
		t.Fatal(r, e)
	}
	if e := os.WriteFile(filepath.Join(f.base.dir, "OTTO_MIGRATION_VALIDATION_ONLY"), []byte("private"), 0600); e != nil {
		t.Fatal(e)
	}
	if r, e := composeSkillsReview(ctx, f.base.store, f.manager, f.providers, f.base.bus, f.options); e == nil || r != nil {
		if r != nil {
			r.Close(ctx)
		}
		t.Fatal("validation-only selected profile accepted")
	}
}
func TestSkillsReviewHostCapturedRootsPointerCopied(t *testing.T) {
	codex := "raw /captured/codex/../home"
	original := transcript.RootsEnv{Explicit: "one:two", Isolated: true, CodexHome: &codex}
	copy := copySkillsReviewRoots(original)
	codex = "mutated"
	if copy.CodexHome == nil || *copy.CodexHome != "raw /captured/codex/../home" || copy.Explicit != "one:two" || !copy.Isolated {
		t.Fatal(copy)
	}
	if copySkillsReviewRoots(transcript.RootsEnv{}).CodexHome != nil {
		t.Fatal("invented CODEX_HOME")
	}
}
