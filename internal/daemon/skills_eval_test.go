package daemon

import (
	"context"
	"errors"
	"os"
	"otto/internal/events"
	"otto/internal/proof"
	"otto/internal/skillmodel"
	"otto/internal/workspaces"
	"path/filepath"
	"testing"
	"time"
)

type skillsEvalFixture struct {
	review  *skillsReviewFixture
	options skillsEvalHostOptions
}

func newSkillsEvalFixture(t *testing.T) *skillsEvalFixture {
	t.Helper()
	f := newSkillsReviewFixture(t)
	p, e := proof.New(proof.Options{Store: f.base.store, Events: f.base.bus, MediaDirectory: filepath.Join(t.TempDir(), "proof-media")})
	if e != nil {
		t.Fatal(e)
	}
	raw := f.options.Home
	o := skillsEvalHostOptions{Database: f.options.Database, Library: f.options.Library, Trust: f.options.Trust, Proof: p, Git: newTestDaemonGitStore(f.base.store), GitOptions: newTestDaemonGitOptions(filepath.Join(t.TempDir(), "must-not-run-git"), []string{"GIT_CONFIG_GLOBAL=" + os.DevNull}), Home: f.options.Home, TempDir: f.options.TempDir, ScratchDir: filepath.Join(t.TempDir(), "scratch"), Roots: f.options.Roots, ProviderHome: &raw}
	return &skillsEvalFixture{f, o}
}
func TestSkillsEvalHostConstructorInertRealRuntimeAndScorerBorrowers(t *testing.T) {
	f := newSkillsEvalFixture(t)
	b := f.review.base
	ctx := context.Background()
	sub := b.bus.Subscribe()
	defer sub.Close()
	owner, e := composeSkillsEval(ctx, b.store, f.review.manager, f.review.providers, b.bus, f.options)
	if e != nil {
		t.Fatal(e)
	}
	defer owner.Close(ctx)
	if !owner.runtime.UsesStore(b.store) || !owner.runtime.UsesEvents(b.bus) || !owner.scoring.UsesStore(b.store) || !owner.scoring.UsesEvents(b.bus) || !owner.evals.UsesStore(b.store) || !owner.golden.UsesStore(b.store) || !owner.matrices.UsesStore(b.store) {
		t.Fatal("foreign domain authority")
	}
	for _, path := range []string{f.options.Library.Root, f.options.TempDir, f.options.ScratchDir, filepath.Join(f.options.Home, ".claude.json"), filepath.Join(f.options.Home, ".codex", "config.toml")} {
		if _, e = os.Stat(path); !os.IsNotExist(e) {
			t.Fatal("constructor activated files", path, e)
		}
	}
	if _, e = sub.TryRecv(); !errors.Is(e, events.ErrEmpty) {
		t.Fatal("constructor emitted event", e)
	}
	a, e := b.tokens.Authenticate(ctx, b.token)
	if e != nil {
		t.Fatal(e)
	}
	ws, e := workspaces.New(b.store).Create(ctx, "private eval", t.TempDir(), a.EffectiveUser.ID)
	if e != nil {
		t.Fatal(e)
	}
	rows, e := owner.runtime.List(ctx, a.EffectiveUser, ws.ID)
	if e != nil || len(rows) != 0 {
		t.Fatal(rows, e)
	}
	// This existing source-invalid target settles before Git/Proof/agent startup.
	v, e := owner.runtime.Start(ctx, a.EffectiveUser, ws.ID, skillmodel.StartSkillEvalReq{Mode: "score_only", Target: &skillmodel.EvalTarget{Kind: "path"}})
	if e != nil {
		t.Fatal(e)
	}
	wait, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if e = owner.runtime.Wait(wait, v.ID); e != nil {
		t.Fatal(e)
	}
	got, e := owner.runtime.Get(ctx, a.EffectiveUser, v.ID)
	if e != nil || got.Status != skillmodel.EvalError || got.Error == nil {
		t.Fatal(got, e)
	}
	var sessions int
	if e = b.store.Reader.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions`).Scan(&sessions); e != nil || sessions != 0 {
		t.Fatal("unexpected session startup", sessions, e)
	}
	if e = owner.Close(ctx); e != nil {
		t.Fatal(e)
	}
	if _, e = owner.runtime.List(ctx, a.EffectiveUser, ws.ID); e == nil {
		t.Fatal("closed Eval admitted work")
	}
	if owner.scoring == nil {
		t.Fatal("discarded retained concrete scorer")
	}
	if e = b.store.Reader.Ping(); e != nil {
		t.Fatal("closed borrowed Store", e)
	}
	if _, e = f.options.Proof.Gate(ctx, proof.WorkItemTask, "after-eval-close", ws.ID, "borrowed remains live", "private"); e != nil {
		t.Fatal("borrowed Proof unavailable", e)
	}
	if _, e = b.bus.Publish(events.NotificationsChanged{UserID: a.EffectiveUser.ID}); e != nil {
		t.Fatal("borrowed Bus closed", e)
	}
}
func TestSkillsEvalHostRawProviderHomePresenceAndPointerCapture(t *testing.T) {
	f := newSkillsEvalFixture(t)
	b := f.review.base
	ctx := context.Background()
	a, e := b.tokens.Authenticate(ctx, b.token)
	if e != nil {
		t.Fatal(e)
	}
	ws, e := workspaces.New(b.store).Create(ctx, "private roots", t.TempDir(), a.EffectiveUser.ID)
	if e != nil {
		t.Fatal(e)
	}
	claude := filepath.Join(f.options.Home, ".claude", "skills", "captured-claude")
	codexHome := t.TempDir()
	codex := filepath.Join(codexHome, "skills", "captured-codex")
	for _, dir := range []string{claude, codex} {
		if e = os.MkdirAll(dir, 0700); e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("private skill"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	for _, mode := range []string{"absent", "empty", "present"} {
		t.Run(mode, func(t *testing.T) {
			o := f.options
			providerHome := o.Home
			switch mode {
			case "absent":
				o.ProviderHome = nil
			case "empty":
				providerHome = ""
				o.ProviderHome = &providerHome
			default:
				o.ProviderHome = &providerHome
			}
			capturedCodex := codexHome
			o.Roots.CodexHome = &capturedCodex
			owner, e := composeSkillsEval(ctx, b.store, f.review.manager, f.review.providers, b.bus, o)
			if e != nil {
				t.Fatal(e)
			}
			defer owner.Close(ctx)
			providerHome = filepath.Join(t.TempDir(), "caller-mutated-home")
			capturedCodex = filepath.Join(t.TempDir(), "caller-mutated-codex")
			out, e := owner.runtime.Sources(ctx, a.EffectiveUser, ws.ID)
			if e != nil {
				t.Fatal(e)
			}
			found := map[string]bool{}
			for _, s := range out.Sources {
				if s.Kind == "provider" {
					found[s.Name] = true
				}
			}
			if mode == "present" {
				if !found["captured-claude"] || !found["captured-codex"] {
					t.Fatal("captured pointers changed", found)
				}
			} else if len(found) != 0 {
				t.Fatal("raw HOME absence/empty incorrectly fell back to trusted launch home", found)
			}
		})
	}
}
func TestSkillsEvalHostCloseCancelsAndJoinsQueuedActualSQL(t *testing.T) {
	f := newSkillsEvalFixture(t)
	b := f.review.base
	ctx := context.Background()
	a, e := b.tokens.Authenticate(ctx, b.token)
	if e != nil {
		t.Fatal(e)
	}
	owner, e := composeSkillsEval(ctx, b.store, f.review.manager, f.review.providers, b.bus, f.options)
	if e != nil {
		t.Fatal(e)
	}
	defer owner.Close(ctx)
	b.store.Reader.SetMaxOpenConns(1)
	conn, e := b.store.Reader.Conn(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer conn.Close()
	waits := b.store.Reader.Stats().WaitCount
	done := make(chan error, 1)
	go func() { _, e := owner.runtime.List(ctx, a.EffectiveUser, "queued-workspace"); done <- e }()
	until := time.Now().Add(time.Second)
	for b.store.Reader.Stats().WaitCount == waits && time.Now().Before(until) {
		time.Sleep(time.Millisecond)
	}
	if b.store.Reader.Stats().WaitCount == waits {
		t.Fatal("actual Eval SQL never queued")
	}
	bounded, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if e = owner.Close(bounded); e != nil {
		t.Fatal("Eval Close did not cancel/join", e)
	}
	select {
	case e = <-done:
		if e == nil {
			t.Fatal("canceled SQL succeeded")
		}
	case <-time.After(time.Second):
		t.Fatal("SQL did not return after join")
	}
	conn.Close()
	if e = b.store.Reader.Ping(); e != nil {
		t.Fatal(e)
	}
}
func TestSkillsEvalHostForeignOwnersCanceledMarkerAndRawCopies(t *testing.T) {
	f := newSkillsEvalFixture(t)
	other := newSkillsEvalFixture(t)
	ctx := context.Background()
	for _, alter := range []func(*skillsEvalHostOptions){func(o *skillsEvalHostOptions) { o.Database = nil }, func(o *skillsEvalHostOptions) { o.Database = other.options.Database }, func(o *skillsEvalHostOptions) { o.Proof = other.options.Proof }, func(o *skillsEvalHostOptions) { o.Proof = &proof.Service{} }, func(o *skillsEvalHostOptions) { o.Git = other.options.Git }, func(o *skillsEvalHostOptions) { o.Trust = other.options.Trust }, func(o *skillsEvalHostOptions) { o.Library = nil }, func(o *skillsEvalHostOptions) { o.TempDir = "" }} {
		o := f.options
		alter(&o)
		if owner, e := composeSkillsEval(ctx, f.review.base.store, f.review.manager, f.review.providers, f.review.base.bus, o); e == nil || owner != nil {
			if owner != nil {
				owner.Close(ctx)
			}
			t.Fatal("foreign/missing owner accepted")
		}
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if owner, e := composeSkillsEval(canceled, f.review.base.store, f.review.manager, f.review.providers, f.review.base.bus, f.options); !errors.Is(e, context.Canceled) || owner != nil {
		t.Fatal(owner, e)
	}
	if e := os.WriteFile(filepath.Join(f.review.base.dir, "OTTO_MIGRATION_VALIDATION_ONLY"), []byte("private"), 0600); e != nil {
		t.Fatal(e)
	}
	if owner, e := composeSkillsEval(ctx, f.review.base.store, f.review.manager, f.review.providers, f.review.base.bus, f.options); e == nil || owner != nil {
		if owner != nil {
			owner.Close(ctx)
		}
		t.Fatal("validation profile accepted")
	}
	empty := ""
	codex := "raw/codex/../home"
	o := f.options
	o.ProviderHome = &empty
	o.Roots.CodexHome = &codex
	o.GitOptions.Environment = []string{"captured"}
	copy := copySkillsEvalOptions(o)
	empty = "mutated"
	codex = "mutated"
	o.GitOptions.Environment[0] = "mutated"
	if copy.ProviderHome == nil || *copy.ProviderHome != "" || copy.Roots.CodexHome == nil || *copy.Roots.CodexHome != "raw/codex/../home" || copy.GitOptions.Environment[0] != "captured" {
		t.Fatal(copy)
	}
	if copySkillsEvalOptions(skillsEvalHostOptions{}).ProviderHome != nil {
		t.Fatal("invented raw HOME")
	}
}
