package runwithotto

import (
	"context"
	"errors"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/issues"
	"otto/internal/proof"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workgraph"
	"path/filepath"
	"testing"
)

func runFixture(t *testing.T) (*Service, *state.Store, Run, proof.Pack) {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	db, err := state.Open(ctx, filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Writer.Exec(`INSERT INTO workspaces(id,name,root_path,created_at) VALUES('ws','private','/owned','2026-10-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	bus, err := events.NewBus(32)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(bus.Close)
	p, err := proof.New(proof.Options{Store: db, Events: bus})
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(Options{Store: db, Proof: p, Secrets: secrets.NewFileStore(t.TempDir()), DataDir: dir, Lifecycle: ctx})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	run, err := s.Repository().Create(ctx, NewRun{WorkspaceID: "ws", Title: "Proof fixture", SourceKind: SourceFinding, SourceRef: "fixture", Goal: "No external publication", Mode: SingleAgent, Provider: "claude", OriginKind: OriginSlack, CreatedBy: "root"})
	if err != nil {
		t.Fatal(err)
	}
	pack, err := p.Gate(ctx, proof.WorkItemTask, run.ID, "ws", "Proof", "root")
	if err != nil {
		t.Fatal(err)
	}
	approved, passed, missing, bad := "approved", "passed", "missing-repo", "not-json"
	if err := s.Repository().SetFields(ctx, run.ID, Patch{ApprovalDecision: &approved, ProofStatus: &passed, ProofPackID: &pack.ID, RepoID: &missing, PRDraftJSON: &bad}); err != nil {
		t.Fatal(err)
	}
	return s, db, run, pack
}

func sourceFixture(t *testing.T) (*Sources, *Service) {
	t.Helper()
	s, _, _, _ := runFixture(t)
	clients := issues.NewClientPool()
	t.Cleanup(clients.CloseIdleConnections)
	sources, e := NewSources(SourcesOptions{Service: s, Clients: clients})
	if e != nil {
		t.Fatal(e)
	}
	return sources, s
}

func sourceProblem(t *testing.T, e error, kind core.Kind) {
	t.Helper()
	var p core.Error
	if !errors.As(e, &p) || p.Kind != kind {
		t.Fatal(kind, e)
	}
}

// These source control units exercise real DB/events only, never a substitute
// stage runner. Full Runtime construction/agent execution has separate gates.
func controlFixture(t *testing.T) (*Runtime, Run, *events.Bus) {
	t.Helper()
	sources, s := sourceFixture(t)
	bus, e := events.NewBus(32)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(bus.Close)
	ctx, cancel := context.WithCancel(s.ctx)
	r := &Runtime{o: RuntimeOptions{Service: s, Sources: sources, Events: bus, Workgraph: workgraph.New(workgraph.NewRepo(s.o.Store), bus)}, ctx: ctx, cancel: cancel, engine: NewEngine(ctx)}
	r.stopService = context.AfterFunc(s.ctx, cancel)
	t.Cleanup(r.Close)
	run, e := s.repo.Create(ctx, NewRun{WorkspaceID: "ws", Title: "Control fixture", SourceKind: SourceChannel, SourceRef: "thread", Mode: SingleAgent, OriginKind: OriginUI, CreatedBy: "root"})
	if e != nil {
		t.Fatal(e)
	}
	return r, run, bus
}
