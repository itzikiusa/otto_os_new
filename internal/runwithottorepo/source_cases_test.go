package runwithottorepo

import (
	"context"
	"otto/internal/state"
	"path/filepath"
	"testing"
)

func sourceRepoFixture(t *testing.T) (*Repository, NewRun) {
	t.Helper()
	ctx := context.Background()
	db, e := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.Close() })
	if _, e = db.Writer.Exec(`INSERT INTO workspaces(id,name,root_path,created_at) VALUES('ws','ws','/owned','2026-10-01T00:00:00Z')`); e != nil {
		t.Fatal(e)
	}
	chat, thread, user := "C1", "T1", "U1"
	return NewRepository(db), NewRun{WorkspaceID: "ws", Title: "Fix login", SourceKind: SourceFinding, SourceRef: "f1", Goal: "Fix the finding", Mode: SingleAgent, Provider: "claude", Model: "opus", OriginKind: OriginSlack, OriginChat: &chat, OriginThread: &thread, OriginUser: &user, CreatedBy: "root"}
}
func sourceCreate(t *testing.T, r *Repository, n NewRun) Run {
	t.Helper()
	v, e := r.Create(context.Background(), n)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func TestSourceCreateGetRoundtrip(t *testing.T) {
	r, n := sourceRepoFixture(t)
	run := sourceCreate(t, r, n)
	if run.Status != StatusQueued || run.SourceKind != SourceFinding || run.Mode != SingleAgent {
		t.Fatal(run)
	}
	got, e := r.Get(context.Background(), run.ID)
	if e != nil || got.ID != run.ID || got.Title != "Fix login" || got.OriginChat == nil || *got.OriginChat != "C1" || got.Model != "opus" {
		t.Fatal(got, e)
	}
}
func TestSourceCASBlocksStaleTransition(t *testing.T) {
	r, n := sourceRepoFixture(t)
	v := sourceCreate(t, r, n)
	ctx := context.Background()
	ok, e := r.SetStatusCAS(ctx, v.ID, StatusQueued, StatusResolvingSource)
	if e != nil || !ok {
		t.Fatal(ok, e)
	}
	ok, e = r.SetStatusCAS(ctx, v.ID, StatusQueued, StatusBuildingContext)
	if e != nil || ok {
		t.Fatal(ok, e)
	}
	got, e := r.Get(ctx, v.ID)
	if e != nil || got.Status != StatusResolvingSource {
		t.Fatal(got, e)
	}
}
func TestSourceCancelNeverOverwritesFinishedRun(t *testing.T) {
	r, n := sourceRepoFixture(t)
	v := sourceCreate(t, r, n)
	ctx := context.Background()
	ok, e := r.CancelIfActive(ctx, v.ID)
	if e != nil || !ok {
		t.Fatal(ok, e)
	}
	got, e := r.Get(ctx, v.ID)
	if e != nil || got.Status != StatusCancelled {
		t.Fatal(got, e)
	}
	done := sourceCreate(t, r, n)
	ok, e = r.SetStatusCAS(ctx, done.ID, StatusQueued, StatusCompleted)
	if e != nil || !ok {
		t.Fatal(ok, e)
	}
	ok, e = r.CancelIfActive(ctx, done.ID)
	if e != nil || ok {
		t.Fatal(ok, e)
	}
	got, e = r.Get(ctx, done.ID)
	if e != nil || got.Status != StatusCompleted {
		t.Fatal(got, e)
	}
}
func TestSourceSetErrorNeverOverwritesTerminalStatus(t *testing.T) {
	r, n := sourceRepoFixture(t)
	v := sourceCreate(t, r, n)
	ctx := context.Background()
	if e := r.SetStatus(ctx, v.ID, StatusCancelled); e != nil {
		t.Fatal(e)
	}
	ok, e := r.SetError(ctx, v.ID, "worktree vanished")
	if e != nil || ok {
		t.Fatal(ok, e)
	}
	got, e := r.Get(ctx, v.ID)
	if e != nil || got.Status != StatusCancelled {
		t.Fatal(got, e)
	}
	live := sourceCreate(t, r, n)
	ok, e = r.SetError(ctx, live.ID, "boom")
	if e != nil || !ok {
		t.Fatal(ok, e)
	}
	got, e = r.Get(ctx, live.ID)
	if e != nil || got.Status != StatusFailed || got.Error == nil || *got.Error != "boom" {
		t.Fatal(got, e)
	}
}
func TestSourceSetFieldsAndEvents(t *testing.T) {
	r, n := sourceRepoFixture(t)
	v := sourceCreate(t, r, n)
	ctx := context.Background()
	branch := "otto-run/x"
	risk, total := int64(42), int64(3)
	if e := r.SetFields(ctx, v.ID, Patch{Branch: &branch, RiskScore: &risk, FindingsTotal: &total}); e != nil {
		t.Fatal(e)
	}
	got, e := r.Get(ctx, v.ID)
	if e != nil || got.Branch == nil || *got.Branch != branch || got.RiskScore == nil || *got.RiskScore != 42 || got.FindingsTotal != 3 || got.Title != "Fix login" {
		t.Fatal(got, e)
	}
	stage := "provisioning"
	if _, e = r.AddEvent(ctx, NewEvent{RunID: v.ID, WorkspaceID: "ws", Kind: "stage_ok", Status: &stage, Message: "worktree ready"}); e != nil {
		t.Fatal(e)
	}
	events, e := r.ListEvents(ctx, v.ID)
	if e != nil || len(events) != 1 || events[0].Message != "worktree ready" {
		t.Fatal(events, e)
	}
}
func TestSourceFindAwaitingOnlyMatchesAwaiting(t *testing.T) {
	r, n := sourceRepoFixture(t)
	v := sourceCreate(t, r, n)
	ctx := context.Background()
	found, e := r.FindAwaitingForThread(ctx, "ws", "C1", n.OriginThread)
	if e != nil || found != nil {
		t.Fatal(found, e)
	}
	if e = r.SetStatus(ctx, v.ID, StatusAwaitingApproval); e != nil {
		t.Fatal(e)
	}
	found, e = r.FindAwaitingForThread(ctx, "ws", "C1", n.OriginThread)
	if e != nil || found == nil || found.ID != v.ID {
		t.Fatal(found, e)
	}
	wrong := "OTHER"
	found, e = r.FindAwaitingForThread(ctx, "ws", "C1", &wrong)
	if e != nil || found != nil {
		t.Fatal(found, e)
	}
}
func TestSourceResumableVersusInterruptedPartition(t *testing.T) {
	r, n := sourceRepoFixture(t)
	a := sourceCreate(t, r, n)
	b := sourceCreate(t, r, n)
	c := sourceCreate(t, r, n)
	ctx := context.Background()
	if e := r.SetStatus(ctx, b.ID, StatusExecuting); e != nil {
		t.Fatal(e)
	}
	if e := r.SetStatus(ctx, c.ID, StatusCompleted); e != nil {
		t.Fatal(e)
	}
	res, e := r.ListResumable(ctx)
	if e != nil {
		t.Fatal(e)
	}
	inter, e := r.ListInterrupted(ctx)
	if e != nil {
		t.Fatal(e)
	}
	contains := func(rows []Run, id string) bool {
		for _, r := range rows {
			if r.ID == id {
				return true
			}
		}
		return false
	}
	if !contains(res, a.ID) || !contains(inter, b.ID) || contains(res, c.ID) || contains(inter, c.ID) {
		t.Fatal(res, inter)
	}
}
func TestSourceWorkspaceListLimitsAndTerminalProtectionAllStatuses(t *testing.T) {
	r, n := sourceRepoFixture(t)
	ctx := context.Background()
	for _, status := range []Status{StatusCompleted, StatusFailed, StatusRejected, StatusCancelled} {
		v := sourceCreate(t, r, n)
		if e := r.SetStatus(ctx, v.ID, status); e != nil {
			t.Fatal(e)
		}
		if ok, e := r.CancelIfActive(ctx, v.ID); e != nil || ok {
			t.Fatal(status, ok, e)
		}
		if ok, e := r.SetError(ctx, v.ID, "late"); e != nil || ok {
			t.Fatal(status, ok, e)
		}
	}
	rows, e := r.ListByWorkspace(ctx, "ws", 2)
	if e != nil || len(rows) != 2 {
		t.Fatal(rows, e)
	}
	rows, e = r.ListByWorkspace(ctx, "other", 200)
	if e != nil || len(rows) != 0 {
		t.Fatal(rows, e)
	}
}
