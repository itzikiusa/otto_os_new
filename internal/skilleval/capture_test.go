package skilleval

import (
	"context"
	"os"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/meta"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/skillmodel"
	"otto/internal/skillrepo"
	"otto/internal/state"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSourceCaptureUnknownProviderPersistsRealSlotFailureWithoutChild(t *testing.T) {
	ctx := context.Background()
	db, e := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	u, e := identity.New(db).Create(ctx, "root", "private-unused", "Root", true)
	if e != nil {
		t.Fatal(e)
	}
	ws, e := workspaces.New(db).Create(ctx, "Owned", t.TempDir(), u.ID)
	if e != nil {
		t.Fatal(e)
	}
	bus, e := events.NewBus(32)
	if e != nil {
		t.Fatal(e)
	}
	defer bus.Close()
	reg := meta.NewRegistry(nil, meta.Host{ResolvesOnPath: func(string) bool { return false }, LookupEnv: func(string) (string, bool) { return "", false }})
	m := sessionmanager.New(sessionsrepo.New(db), bus, reg, sessionmanager.Options{Home: t.TempDir(), DataDir: t.TempDir()})
	defer m.ShutdownForRestart(ctx)
	repo := skillrepo.NewEvals(db)
	v, e := repo.CreateEval(ctx, ws.ID, "skill", "task", "unknown-private-provider", 1, nil)
	if e != nil {
		t.Fatal(e)
	}
	base := skillmodel.EvalValidationState{Name: "quality", Validation: "quality", Provider: "unknown-private-provider", Status: "pending", Findings: []skillmodel.EvalFinding{}}
	it, e := repo.AddIteration(ctx, v.ID, 1, nil, "skill", "body", "unknown-private-provider", []skillmodel.EvalValidationState{base})
	if e != nil {
		t.Fatal(e)
	}
	slot := liveSlot{Repo: repo, IterID: it.ID, Agent: &base}
	driver := captureDriver{Manager: m}
	out := filepath.Join(t.TempDir(), "output")
	got := driver.run(ctx, ws, u, "unknown-private-provider", ws.RootPath, "private prompt", out, time.Second, true, &atomic.Bool{}, slot)
	if !got.Errored || got.SessionID != nil {
		t.Fatal(got)
	}
	after, e := repo.GetIteration(ctx, it.ID)
	if e != nil || len(after.Agents) != 1 || after.Agents[0].Status != "error" || !strings.HasPrefix(after.Agents[0].Note, "could not start: ") {
		t.Fatal(after.Agents, e)
	}
	flag := &atomic.Bool{}
	flag.Store(true)
	sourceWrite(t, out, "[]")
	got = driver.run(ctx, ws, u, "unknown-private-provider", ws.RootPath, "unused", out, time.Second, true, flag, slot)
	if !got.Errored {
		t.Fatal(got)
	}
	if _, e = os.Stat(out); !os.IsNotExist(e) {
		t.Fatal("source removes stale result even before cancel check", e)
	}
}
