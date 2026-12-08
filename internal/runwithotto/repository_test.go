//go:build !otto_git_plugin_only

package runwithotto

import (
	"context"
	"errors"
	"otto/internal/core"
	"otto/internal/gitservice"
	"otto/internal/orderedjson"
	"otto/internal/proof"
	"testing"
	"time"
)

func TestSourceRunOpenPRRechecksLiveProofInsteadOfCachedRunStatus(t *testing.T) {
	s, db, run, pack := runFixture(t)
	ctx := context.Background()
	for _, status := range []proof.ProofStatus{proof.StatusFailed, proof.StatusMissing, proof.StatusPartial} {
		if _, err := db.Writer.Exec(`UPDATE proof_packs SET status=? WHERE id=?`, status, pack.ID); err != nil {
			t.Fatal(err)
		}
		_, err := s.OpenPR(ctx, run.ID)
		var problem core.Error
		if !errors.As(err, &problem) || problem.Kind != core.Conflict {
			t.Fatal("live proof bypassed", status, err)
		}
	}
	if _, err := db.Writer.Exec(`UPDATE proof_packs SET status='passed' WHERE id=?`, pack.ID); err != nil {
		t.Fatal(err)
	}
	deleted := "deleted-pack"
	if err := s.Repository().SetFields(ctx, run.ID, Patch{ProofPackID: &deleted}); err != nil {
		t.Fatal(err)
	}
	_, err := s.OpenPR(ctx, run.ID)
	var problem core.Error
	if !errors.As(err, &problem) || problem.Kind != core.Conflict {
		t.Fatal(err)
	}
}

func TestSourceRunRepositoryPatchCannotClearAndTracksActualEvents(t *testing.T) {
	s, db, run, _ := runFixture(t)
	ctx := context.Background()
	base := "durable-base"
	if err := s.Repository().SetFields(ctx, run.ID, Patch{BaseCommit: &base}); err != nil {
		t.Fatal(err)
	}
	if err := s.Repository().SetFields(ctx, run.ID, Patch{}); err != nil {
		t.Fatal(err)
	}
	fresh, err := s.Repository().Get(ctx, run.ID)
	if err != nil || fresh.BaseCommit == nil || *fresh.BaseCommit != base || fresh.Status != StatusQueued || fresh.Mode != SingleAgent {
		t.Fatal(fresh, err)
	}
	event, err := s.Repository().AddEvent(ctx, NewEvent{RunID: run.ID, WorkspaceID: "ws", Kind: "note", Message: "actual persistence"})
	if err != nil || event.ID == "" {
		t.Fatal(event, err)
	}
	var count int
	if err := db.Reader.QueryRow(`SELECT count(*) FROM otto_run_events WHERE run_id=?`, run.ID).Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	if _, err := db.Writer.Exec(`UPDATE otto_runs SET status='invalid' WHERE id=?`, run.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Repository().Get(ctx, run.ID); err == nil {
		t.Fatal("corrupt status accepted")
	}
}

func TestSourceOpeningOldRunPackAppliesRepositoriesConfiguredPolicy(t *testing.T) {
	s, _, run, pack := runFixture(t)
	ctx := context.Background()
	repo, err := s.gitStore.CreateRepo(ctx, gitservice.NewRepo{WorkspaceID: run.WorkspaceID, Name: "policy", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.o.Proof.Repository().SetRepoProofConfig(ctx, repo.ID, proof.RepoProofConfig{RequireCI: true}); err != nil {
		t.Fatal(err)
	}
	if err = s.repo.SetFields(ctx, run.ID, Patch{RepoID: &repo.ID}); err != nil {
		t.Fatal(err)
	}
	for _, e := range []struct {
		kind   proof.ArtifactKind
		title  string
		status proof.ArtifactStatus
	}{{proof.ArtifactDiff, "diff", proof.ArtifactInfo}, {proof.ArtifactCommand, "cargo test", proof.ArtifactPassed}} {
		if _, err = s.o.Proof.UpsertContentArtifact(ctx, pack, e.kind, e.title, "evidence", e.status, orderedjson.New(), "root"); err != nil {
			t.Fatal(err)
		}
	}
	before, err := s.o.Proof.RecomputeAndEmit(ctx, pack.ID)
	if err != nil || before.Status != proof.StatusPassed {
		t.Fatal(before, err)
	}
	_, err = s.OpenPR(ctx, run.ID)
	var problem core.Error
	if !errors.As(err, &problem) || problem.Kind != core.Conflict {
		t.Fatal(err)
	}
	fresh, err := s.o.Proof.Repository().GetPack(ctx, pack.ID)
	if err != nil || fresh.RepoID == nil || *fresh.RepoID != repo.ID || fresh.Status != proof.StatusPartial {
		t.Fatal(fresh, err)
	}
}

func TestSourcePublicationOrderingDraftCodecAndRuntimeFileExceptions(t *testing.T) {
	approved, passed := "approved", "passed"
	for _, c := range []struct {
		approval, proof *string
		draft, repo     bool
		want            OpenPRBlock
	}{{nil, nil, false, false, NotApproved}, {&approved, nil, false, false, ProofNotPassed}, {&approved, &passed, false, false, NoDraft}, {&approved, &passed, true, false, NoRepo}, {&approved, &passed, true, true, ""}} {
		if got := OpenPRBlockReason(c.approval, c.proof, c.draft, c.repo); got != c.want {
			t.Fatal(got, c.want)
		}
	}
	for _, name := range []string{".mcp.json", ".agents/mcp_config.json", ".grok/config.toml", ".env", ".env.local", "dir/.DS_Store"} {
		if !runtimeFile(gitservice.FileChange{Kind: "untracked", Path: name}) || runtimeFile(gitservice.FileChange{Kind: "modified", Path: name}) {
			t.Fatal(name)
		}
	}
	if runtimeFile(gitservice.FileChange{Kind: "untracked", Path: "app.txt"}) || runtimeFile(gitservice.FileChange{Kind: "untracked", Path: "nested/.env"}) {
		t.Fatal("non-runtime source path bypassed")
	}
	for _, raw := range []string{`not-json`, `{"title":"T","description":"D","source_branch":"s"}`, `{"title":null,"description":"D","source_branch":"s","target_branch":"t"}`, `{"title":"T","title":"X","description":"D","source_branch":"s","target_branch":"t"}`} {
		if _, err := decodeDraft(raw); err == nil {
			t.Fatal(raw)
		}
	}
	draft, err := decodeDraft(`{"title":"T","description":"D","source_branch":"s","target_branch":"t","allow_unproven":true}`)
	if err != nil || draft.Title != "T" || draft.AllowUnproven != nil {
		t.Fatal(draft, err)
	}
}

func TestRunPublicationClaimsAndProvisionLocksReleaseAndClose(t *testing.T) {
	release, ok := claimPublication("owned-claim")
	if !ok {
		t.Fatal("first claim")
	}
	if _, ok := claimPublication("owned-claim"); ok {
		t.Fatal("duplicate claim")
	}
	release()
	release, ok = claimPublication("owned-claim")
	if !ok {
		t.Fatal("released claim retained")
	}
	release()
	ctx := context.Background()
	unlock, err := lockProvision(ctx, "owned-lock")
	if err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if release, err := lockProvision(canceled, "owned-lock"); err == nil {
		release()
		t.Fatal("canceled waiter admitted")
	}
	unlock()
	provisioning.Lock()
	remaining := len(provisioning.entries)
	provisioning.Unlock()
	if remaining != 0 {
		t.Fatal("idle keyed locks leaked", remaining)
	}
	s, _, _, _ := runFixture(t)
	op, done, err := s.admit(ctx)
	if err != nil {
		t.Fatal(err)
	}
	stopped := make(chan struct{})
	go func() { s.Close(); close(stopped) }()
	select {
	case <-op.Done():
	case <-time.After(time.Second):
		t.Fatal("Close failed to cancel")
	}
	select {
	case <-stopped:
		t.Fatal("Close failed to join admitted op")
	default:
	}
	done()
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("Close failed to join")
	}
	if _, _, err := s.admit(ctx); err == nil {
		t.Fatal("closed service admitted")
	}
}
