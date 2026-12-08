//go:build runwithotto_runtime && (darwin || linux) && !otto_git_plugin_only

package runwithotto

import (
	"context"
	"otto/internal/gitservice"
	"otto/internal/issues"
	"otto/internal/proof"
	"testing"
)

func TestActualRunSourceProvisionAndProofStagesUseRecordedWorktree(t *testing.T) {
	s, db, run, _ := runFixture(t)
	ctx := context.Background()
	root := runGitRepo(t)
	runWrite(t, root, "app.txt", "base\n")
	runGit(t, root, "add", "app.txt")
	runGit(t, root, "commit", "-qm", "base")
	repo, e := s.gitStore.CreateRepo(ctx, gitservice.NewRepo{WorkspaceID: run.WorkspaceID, Name: "stages", Path: root})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = db.Writer.Exec(`UPDATE otto_runs SET source_kind='channel',repo_id=?,goal='Handle task',context_summary='Captured source body' WHERE id=?`, repo.ID, run.ID); e != nil {
		t.Fatal(e)
	}
	clients := issues.NewClientPool()
	defer clients.CloseIdleConnections()
	sources, e := NewSources(SourcesOptions{Service: s, Clients: clients})
	if e != nil {
		t.Fatal(e)
	}
	// Concrete stage-unit fixture: only these stages run; no fake executor,
	// review verdict or alternate source adapter stands in for full Runtime.
	runtime := &Runtime{o: RuntimeOptions{Service: s, Sources: sources}}
	run, e = s.repo.Get(ctx, run.ID)
	if e != nil {
		t.Fatal(e)
	}
	if e = runtime.stageResolve(ctx, run); e != nil {
		t.Fatal(e)
	}
	run, e = s.repo.Get(ctx, run.ID)
	if e != nil || run.RepoPath == nil || *run.RepoPath != root || run.BaseBranch == nil || *run.BaseBranch != runGit(t, root, "branch", "--show-current") || run.ContextSummary == nil || *run.ContextSummary != "Captured source body" {
		t.Fatal(run, e)
	}
	if e = runtime.stageProvision(ctx, run); e != nil {
		t.Fatal(e)
	}
	run, e = s.repo.Get(ctx, run.ID)
	if e != nil || run.WorktreePath == nil || run.BaseCommit == nil || run.Branch == nil || *run.Branch != "otto-run/"+run.ID {
		t.Fatal(run, e)
	}
	runWrite(t, *run.WorktreePath, "app.txt", "actual change\n")
	runGit(t, *run.WorktreePath, "commit", "-qam", "change")
	summary := "Actual implemented summary"
	if e = s.repo.SetFields(ctx, run.ID, Patch{ResultSummary: &summary}); e != nil {
		t.Fatal(e)
	}
	run, e = s.repo.Get(ctx, run.ID)
	if e != nil {
		t.Fatal(e)
	}
	if e = runtime.stageProve(ctx, run); e != nil {
		t.Fatal(e)
	}
	run, e = s.repo.Get(ctx, run.ID)
	if e != nil || run.ProofPackID == nil || run.ProofStatus == nil || run.RiskScore == nil {
		t.Fatal(run, e)
	}
	pack, e := s.o.Proof.Repository().GetPack(ctx, *run.ProofPackID)
	if e != nil || pack.RepoID == nil || *pack.RepoID != repo.ID {
		t.Fatal(pack, e)
	}
	arts, e := s.o.Proof.Repository().ListArtifacts(ctx, pack.ID)
	if e != nil {
		t.Fatal(e)
	}
	diff, self := false, false
	for _, a := range arts {
		diff = diff || a.Kind == proof.ArtifactDiff
		self = self || a.Kind == proof.ArtifactSelfReview && a.Title == "Agent self-review"
	}
	if !diff || !self {
		t.Fatal(arts)
	}
}
