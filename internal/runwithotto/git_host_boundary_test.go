package runwithotto

import (
	"context"
	"errors"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/issues"
	"otto/internal/orderedjson"
	"otto/internal/proof"
	"otto/internal/secrets"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"testing"
)

type stubRunGitHost struct {
	repos         map[string]RepoRef
	rev           string
	status        WorktreeStatus
	remotePR      RemotePR
	remoteIssue   RemoteIssue
	createdPR     PRSummary
	addCalls      int
	pushRevCalls  int
	createPRCalls int
}

func (s *stubRunGitHost) GetRepo(_ context.Context, id string) (RepoRef, error) {
	repo, ok := s.repos[id]
	if !ok {
		return RepoRef{}, core.Error{Kind: core.NotFound, Detail: "repo"}
	}
	return repo, nil
}

func (s *stubRunGitHost) ListRepos(_ context.Context, workspaceID string) ([]RepoRef, error) {
	var out []RepoRef
	for _, r := range s.repos {
		if r.WorkspaceID == workspaceID {
			out = append(out, r)
		}
	}
	return out, nil
}

func (s *stubRunGitHost) CurrentOrDefaultBranch(context.Context, string) *string {
	b := "main"
	return &b
}

func (s *stubRunGitHost) BranchOrWorktreeExists(context.Context, string, string, string) bool {
	return false
}

func (s *stubRunGitHost) RevParse(context.Context, string, string) (string, error) {
	return s.rev, nil
}

func (s *stubRunGitHost) WorktreeAddIfAbsent(context.Context, string, string, string, string) error {
	s.addCalls++
	return nil
}

func (s *stubRunGitHost) WorktreeAttach(context.Context, string, string, string) error { return nil }
func (s *stubRunGitHost) WorktreeRemove(context.Context, string, string) error         { return nil }
func (s *stubRunGitHost) RepoStatus(context.Context, string) (WorktreeStatus, error) {
	return s.status, nil
}
func (s *stubRunGitHost) OpenProofGitReader(string) (proof.GitRepoReader, func()) { return nil, nil }
func (s *stubRunGitHost) PushBestEffort(context.Context, string, RepoRef)         {}
func (s *stubRunGitHost) PushRevision(context.Context, string, string, string, RepoRef) error {
	s.pushRevCalls++
	return nil
}
func (s *stubRunGitHost) CreatePR(context.Context, RepoRef, CreatePRRequest) (PRSummary, error) {
	s.createPRCalls++
	return s.createdPR, nil
}
func (s *stubRunGitHost) GetPR(context.Context, RepoRef, string) (RemotePR, error) {
	return s.remotePR, nil
}
func (s *stubRunGitHost) GetIssue(context.Context, RepoRef, string) (RemoteIssue, error) {
	return s.remoteIssue, nil
}

func newBoundaryRunService(t *testing.T, host RunGitHost) (*Service, *Sources, *proof.Service, Run, proof.Pack) {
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
	s, err := New(Options{Store: db, Proof: p, Secrets: secrets.NewFileStore(t.TempDir()), DataDir: dir, GitHost: host, Lifecycle: ctx})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	clients := issues.NewClientPool()
	t.Cleanup(clients.CloseIdleConnections)
	src, err := NewSources(SourcesOptions{Service: s, Clients: clients})
	if err != nil {
		t.Fatal(err)
	}
	run, err := s.Repository().Create(ctx, NewRun{WorkspaceID: "ws", Title: "Boundary run", SourceKind: SourceChannel, SourceRef: "thread", Goal: "Verify boundary", Mode: SingleAgent, Provider: "claude", OriginKind: OriginUI, CreatedBy: "root"})
	if err != nil {
		t.Fatal(err)
	}
	pack, err := p.Gate(ctx, proof.WorkItemTask, run.ID, "ws", "Boundary", "root")
	if err != nil {
		t.Fatal(err)
	}
	return s, src, p, run, pack
}

func TestRunGitHostNeutralFailsClosedAcrossGitBoundaries(t *testing.T) {
	s, src, p, run, pack := newBoundaryRunService(t, NewNeutralRunGitHost())
	ctx := context.Background()

	_, err := src.ResolveRepo(ctx, "ws", "root", nil, SourceChannel, "")
	var ce core.Error
	if !errors.As(err, &ce) || ce.Kind != core.Conflict {
		t.Fatalf("neutral ResolveRepo should fail closed with core.Conflict, got %v", err)
	}
	_, _, _, err = s.ProvisionWorktree(ctx, run, RepoRef{ID: "r1", WorkspaceID: "ws", Name: "r", Path: t.TempDir()})
	if !errors.As(err, &ce) || ce.Kind != core.Conflict {
		t.Fatalf("neutral ProvisionWorktree should fail closed with core.Conflict, got %v", err)
	}
	_, err = src.Resolve(ctx, Run{WorkspaceID: "ws", SourceKind: SourceGithubPR, SourceRef: "acme/app#7"}, RepoRef{Name: "app"})
	if !errors.As(err, &ce) || ce.Kind != core.Conflict {
		t.Fatalf("neutral Resolve(PR) should fail closed with core.Conflict, got %v", err)
	}
	_, err = src.Resolve(ctx, Run{WorkspaceID: "ws", SourceKind: SourceGithubIssue, SourceRef: "acme/app#9"}, RepoRef{Name: "app"})
	if !errors.As(err, &ce) || ce.Kind != core.Conflict {
		t.Fatalf("neutral Resolve(Issue) should fail closed with core.Conflict, got %v", err)
	}
	reader, closeGit := s.gitHost.OpenProofGitReader(t.TempDir())
	if closeGit != nil {
		defer closeGit()
	}
	if _, err = p.AssembleDiffFrom(ctx, pack, reader, nil); !errors.As(err, &ce) || ce.Kind != core.Conflict {
		t.Fatalf("neutral AssembleDiffFrom should fail closed with core.Conflict, got %v", err)
	}
}

func TestRunGitHostCustomStubDrivesProvisionSourceAndOpenPRWithoutGitService(t *testing.T) {
	repoID := "repo-1"
	wt := t.TempDir()
	branch := "otto-run/test"
	head := "deadbeef1234567890"
	stub := &stubRunGitHost{
		repos: map[string]RepoRef{
			repoID: {ID: repoID, WorkspaceID: "ws", Name: "widgets", Path: t.TempDir()},
		},
		rev: head,
		status: WorktreeStatus{
			Branch:  branch,
			Changes: []FileChange{{Kind: "untracked", Path: ".mcp.json"}},
		},
		remotePR: RemotePR{
			Number:        42,
			Title:         "Tighten boundary",
			DescriptionMD: "Details",
			URL:           "https://example.test/pr/42",
			Comments:      []RemotePRComment{{Author: "alice", Body: "LGTM"}},
		},
		createdPR: PRSummary{Number: 99, Title: "Boundary PR", URL: "https://example.test/pr/99"},
	}
	s, src, p, run, pack := newBoundaryRunService(t, stub)
	ctx := context.Background()

	gotRepo, err := src.ResolveRepo(ctx, "ws", "root", &repoID, SourceChannel, "")
	if err != nil || gotRepo.ID != repoID {
		t.Fatalf("ResolveRepo got=%+v err=%v", gotRepo, err)
	}
	resolved, err := src.Resolve(ctx, Run{WorkspaceID: "ws", SourceKind: SourceGithubPR, SourceRef: "acme/widgets#42"}, gotRepo)
	if err != nil || !strings.Contains(resolved.Title, "PR #42") {
		t.Fatalf("Resolve PR got=%+v err=%v", resolved, err)
	}
	gotBranch, gotWT, gotBase, err := s.ProvisionWorktree(ctx, run, gotRepo)
	if err != nil || gotBase != head || gotBranch == "" || gotWT == "" || stub.addCalls != 1 {
		t.Fatalf("ProvisionWorktree branch=%q wt=%q base=%q err=%v calls=%d", gotBranch, gotWT, gotBase, err, stub.addCalls)
	}

	meta := orderedjson.New()
	meta.Set("head_commit", head)
	if _, err := p.UpsertContentArtifact(ctx, pack, proof.ArtifactDiff, "Working tree diff", "diff --git a/x b/x", proof.ArtifactPassed, meta, "test"); err != nil {
		t.Fatal(err)
	}
	if _, err := p.UpsertContentArtifact(ctx, pack, proof.ArtifactCommand, "go test ./...", "ok", proof.ArtifactPassed, orderedjson.New(), "test"); err != nil {
		t.Fatal(err)
	}
	approved := "approved"
	draft := `{"title":"Boundary PR","description":"Body","source_branch":"` + branch + `","target_branch":"main"}`
	if err := s.Repository().SetFields(ctx, run.ID, Patch{
		RepoID:           &repoID,
		Branch:           &branch,
		WorktreePath:     &wt,
		ProofPackID:      &pack.ID,
		ApprovalDecision: &approved,
		PRDraftJSON:      &draft,
	}); err != nil {
		t.Fatal(err)
	}
	pr, err := s.OpenPR(ctx, run.ID)
	if err != nil || pr.URL != "https://example.test/pr/99" || stub.pushRevCalls != 1 || stub.createPRCalls != 1 {
		t.Fatalf("OpenPR got=%+v err=%v push=%d create=%d", pr, err, stub.pushRevCalls, stub.createPRCalls)
	}
	fresh, err := s.Repository().Get(ctx, run.ID)
	if err != nil || fresh.PRURL == nil || *fresh.PRURL != "https://example.test/pr/99" {
		t.Fatalf("expected persisted PRURL, got %+v err=%v", fresh.PRURL, err)
	}
}
