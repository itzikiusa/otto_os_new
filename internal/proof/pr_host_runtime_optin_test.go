//go:build proof_runtime && (darwin || linux) && !otto_git_plugin_only

package proof

import (
	"context"
	"otto/internal/events"
	"otto/internal/gitservice"
	"testing"
)

// Coordinator-only: real local Git, no provider/remote requests or user profile.
func TestSourcePRAfterCreatedActualGitLinkCICheckAndBestEffort(t *testing.T) {
	ctx := context.Background()
	_, root := proofGitFixture(t)
	proofWrite(t, root, "auth.go", []byte("package auth\n"))
	proofFixtureGit(t, root, "add", ".")
	proofFixtureGit(t, root, "commit", "-qm", "base")
	base := proofFixtureGit(t, root, "rev-parse", "HEAD")
	proofWrite(t, root, "auth.go", []byte("package auth\n// changed authentication\n"))
	proofFixtureGit(t, root, "commit", "-qam", "change")
	s, db, bus := proofFixture(t)
	p, err := s.Gate(ctx, WorkItemTask, "post-pr", "pack-workspace", "PR", "u")
	if err != nil {
		t.Fatal(err)
	}
	req := gitservice.CreatePrRequest{ProofPackID: &p.ID, Title: "Fix authentication", Description: "All tests pass now and CI is green.", TargetBranch: base}
	repo := gitservice.Repo{ID: "actual-repo", WorkspaceID: "different-workspace", Path: root}
	sub := bus.Subscribe()
	defer sub.Close()
	if err := s.AfterPRCreated(ctx, repo, 7, req, gitservice.CIStatus{State: "success", Total: 2, Passed: 2}); err != nil {
		t.Fatal(err)
	}
	linked, err := s.repo.GetPack(ctx, p.ID)
	if err != nil || linked.RepoID == nil || *linked.RepoID != repo.ID || linked.PRNumber == nil || *linked.PRNumber != 7 || linked.Status != StatusFailed {
		t.Fatal(linked, err)
	}
	arts, err := s.repo.ListArtifacts(ctx, p.ID)
	if err != nil || len(arts) != 2 {
		t.Fatal(arts, err)
	}
	seenCI, seenCheck := false, false
	for _, a := range arts {
		if a.Kind == ArtifactCI {
			seenCI = a.Status == ArtifactPassed && a.CreatedBy == "otto"
		}
		if a.Kind == ArtifactPRCheck {
			seenCheck = a.Status == ArtifactFailed && a.CreatedBy == "otto"
		}
	}
	if !seenCI || !seenCheck {
		t.Fatal("real post-create evidence missing", arts)
	}
	for range 2 {
		e, err := sub.TryRecv()
		if _, ok := e.(events.ProofPackUpdated); err != nil || !ok {
			t.Fatal(e, err)
		}
	}
	// A CI insertion failure must not suppress the later real PR check or link.
	p2, err := s.Gate(ctx, WorkItemTask, "post-pr-error", "ws", "PR", "u")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Writer.ExecContext(ctx, "CREATE TRIGGER reject_ci BEFORE INSERT ON proof_artifacts WHEN NEW.kind='ci' BEGIN SELECT RAISE(ABORT,'owned CI failure'); END"); err != nil {
		t.Fatal(err)
	}
	req.ProofPackID = &p2.ID
	if err := s.AfterPRCreated(ctx, repo, 8, req, gitservice.NoCIStatus()); err != nil {
		t.Fatal(err)
	}
	arts, err = s.repo.ListArtifacts(ctx, p2.ID)
	if err != nil || len(arts) != 1 || arts[0].Kind != ArtifactPRCheck {
		t.Fatal("best effort stopped subsequent capture", arts, err)
	}
	linked, err = s.repo.GetPack(ctx, p2.ID)
	if err != nil || linked.PRNumber == nil || *linked.PRNumber != 8 {
		t.Fatal(linked, err)
	}
}
