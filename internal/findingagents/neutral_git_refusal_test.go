package findingagents

import (
	"context"
	"errors"
	"otto/internal/access"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/findingmodel"
	"otto/internal/findingsrepo"
	"otto/internal/identity"
	"otto/internal/meta"
	"otto/internal/state"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
)

func TestFindingAgentsNeutralGitPreservesFindingStateAndPermissions(t *testing.T) {
	ctx := context.Background()
	db, err := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	users := identity.New(db)
	owner, err := users.Create(ctx, "owner", "unused", "Owner", false)
	if err != nil {
		t.Fatal(err)
	}
	viewer, err := users.Create(ctx, "viewer", "unused", "Viewer", false)
	if err != nil {
		t.Fatal(err)
	}
	workspacesRepo := workspaces.New(db)
	ws, err := workspacesRepo.Create(ctx, "ws-neutral", t.TempDir(), owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := workspacesRepo.SetMember(ctx, ws.ID, viewer.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}
	const repoID, reviewID = "saved-neutral-repo", "saved-neutral-review"
	const createdAt = "2026-01-01T00:00:00Z"
	if _, err := db.Writer.ExecContext(ctx, `INSERT INTO repos(id, workspace_id, name, path, created_at) VALUES(?, ?, ?, ?, ?)`, repoID, ws.ID, "Saved repository", t.TempDir(), createdAt); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Writer.ExecContext(ctx, `INSERT INTO pr_reviews(id, repo_id, pr_number, created_at) VALUES(?, ?, 0, ?)`, reviewID, repoID, createdAt); err != nil {
		t.Fatal(err)
	}
	grants := access.NewGrantsRepo(db)
	if err := grants.SetGrants(ctx, owner.ID, []access.Grant{{Feature: access.Git, Capability: access.Edit}}); err != nil {
		t.Fatal(err)
	}
	repo := findingsrepo.New(db)
	f, _, err := repo.Upsert(ctx, findingsrepo.NewFinding{
		ReviewID:    reviewID,
		WorkspaceID: ws.ID,
		RepoID:      repoID,
		Title:       "Neutral finding",
		Severity:    string(findingmodel.SeverityMedium),
		Reviewer:    "fixture",
		Fingerprint: "saved-neutral-finding",
		RunID:       reviewID,
	})
	if err != nil {
		t.Fatal(err)
	}

	bus, err := events.NewBus(16)
	if err != nil {
		t.Fatal(err)
	}
	defer bus.Close()
	providers := meta.NewRegistry(nil, meta.Host{})
	host := &fakeHost{}
	svc, err := New(ctx, Options{
		Store:     db,
		Events:    bus,
		Host:      host,
		Providers: providers,
		Repos:     NewNeutralRepoLookup(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close(ctx)

	// 1) Unauthorized viewer still hits workspace permission check before Git lookup.
	_, err = svc.Action(ctx, viewer, f.ID, Fix)
	var refusal core.Error
	if !errors.As(err, &refusal) || refusal.Kind != core.Forbidden {
		t.Fatalf("expected viewer permission refusal, got %v", err)
	}

	// 2) Authorized owner gets typed neutral Git refusal without mutating Open -> Accepted.
	if _, err := svc.Action(ctx, owner, f.ID, Fix); err == nil || !strings.Contains(err.Error(), ErrGitCapabilityUnavailable.Error()) {
		t.Fatalf("expected neutral Git refusal, got %v", err)
	}
	after, err := repo.GetFull(ctx, f.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Status != findingmodel.StatusOpen {
		t.Fatalf("finding status mutated on neutral Git refusal: got %s want %s", after.Status, findingmodel.StatusOpen)
	}
	if err := grants.CheckGlobal(ctx, owner, access.Git, access.Edit, "check"); err != nil {
		t.Fatalf("owner grants altered on neutral refusal: %v", err)
	}
}
