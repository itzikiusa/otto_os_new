//go:build !otto_git_plugin_only

package runwithotto

import (
	"context"
	"os"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/gitservice"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSourceRejectionIsAnnouncedToOpenPages(t *testing.T) {
	r, run, bus := controlFixture(t)
	ctx := context.Background()
	if e := r.o.Service.repo.SetStatus(ctx, run.ID, StatusAwaitingApproval); e != nil {
		t.Fatal(e)
	}
	sub := bus.Subscribe()
	defer sub.Close()
	note := "Reason"
	got, e := r.Approve(ctx, run.ID, ApproveRequest{Decision: "Rejected", Note: &note}, "Reviewer")
	if e != nil || got.Status != StatusRejected || got.ApprovalDecision == nil || *got.ApprovalDecision != "rejected" || got.ApprovedBy == nil || *got.ApprovedBy != "Reviewer" || got.ApprovedAt == nil {
		t.Fatal(got, e)
	}
	wait, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	event, e := sub.Recv(wait)
	if e != nil {
		t.Fatal(e)
	}
	changed, ok := event.(events.OttoRunUpdated)
	if !ok || changed.RunID != run.ID || changed.Status != "rejected" {
		t.Fatal(event)
	}
	events, e := r.o.Service.repo.ListEvents(ctx, run.ID)
	if e != nil || len(events) != 1 || events[0].Kind != "approval" || events[0].Status == nil || *events[0].Status != "awaiting_approval" || events[0].Message != "Run rejected: Reason" {
		t.Fatal(events, e)
	}
}
func TestSourceCancelPreservesCompletedOutcomeAndWorktree(t *testing.T) {
	r, run, _ := controlFixture(t)
	ctx := context.Background()
	dir := t.TempDir()
	marker := filepath.Join(dir, "sentinel")
	if e := os.WriteFile(marker, []byte("owned"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := r.o.Service.repo.SetFields(ctx, run.ID, Patch{WorktreePath: &dir}); e != nil {
		t.Fatal(e)
	}
	if e := r.o.Service.repo.SetStatus(ctx, run.ID, StatusCompleted); e != nil {
		t.Fatal(e)
	}
	got, e := r.Cancel(ctx, run.ID)
	if e != nil || got.Status != StatusCompleted {
		t.Fatal(got, e)
	}
	if _, e = os.Stat(marker); e != nil {
		t.Fatal("completed worktree was removed", e)
	}
	events, e := r.o.Service.repo.ListEvents(ctx, run.ID)
	if e != nil || len(events) != 0 {
		t.Fatal(events, e)
	}
}
func TestSourceLaunchRejectsForbiddenExplicitRepoBeforeRunCreation(t *testing.T) {
	r, _, _ := controlFixture(t)
	ctx := context.Background()
	db := r.o.Service.o.Store
	if _, e := db.Writer.Exec(`INSERT INTO workspaces(id,name,root_path,created_at) VALUES('foreign','foreign','/owned','2026-10-01T00:00:00Z')`); e != nil {
		t.Fatal(e)
	}
	repo, e := r.o.Service.gitStore.CreateRepo(ctx, gitservice.NewRepo{WorkspaceID: "foreign", Name: "private", Path: t.TempDir()})
	if e != nil {
		t.Fatal(e)
	}
	var before, after int
	if e = db.Reader.QueryRow(`SELECT count(*) FROM otto_runs`).Scan(&before); e != nil {
		t.Fatal(e)
	}
	kind := SourceChannel
	ref := "thread"
	_, e = r.Launch(ctx, "ws", "unprivileged", OriginUI, LaunchOrigin{}, LaunchRequest{SourceKind: &kind, SourceRef: &ref, RepoID: &repo.ID})
	sourceProblem(t, e, core.NotFound)
	if e = db.Reader.QueryRow(`SELECT count(*) FROM otto_runs`).Scan(&after); e != nil || after != before {
		t.Fatal("unauthorized launch wrote a run", before, after, e)
	}
}
func TestSourceApprovalPromptNamesPushAndRemote(t *testing.T) {
	branch := "otto-run/abc"
	prompt := approvalPrompt(Run{ID: "abc", Title: "t", Branch: &branch})
	if !strings.Contains(prompt, "push branch `otto-run/abc`") || !strings.Contains(prompt, "`origin`") {
		t.Fatal(prompt)
	}
}
