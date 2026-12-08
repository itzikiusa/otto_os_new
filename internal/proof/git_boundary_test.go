package proof

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fakeProofGitReader struct {
	path     string
	head     string
	changes  []GitFileChange
	files    []GitDiffFile
	diffText string
}

func (f *fakeProofGitReader) Path() string { return f.path }
func (f *fakeProofGitReader) RevParse(context.Context, string) (string, error) {
	return f.head, nil
}
func (f *fakeProofGitReader) Status(context.Context) (GitRepoStatus, error) {
	return GitRepoStatus{Changes: f.changes}, nil
}
func (f *fakeProofGitReader) DiffSummary(context.Context, *string) ([]GitDiffFile, error) {
	return f.files, nil
}
func (f *fakeProofGitReader) DiffTextCapped(context.Context, *string, int) (string, bool, error) {
	return f.diffText, false, nil
}

func TestProofGitBoundaryWithoutGitService(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _, _ := proofFixture(t)
	pack, err := s.Gate(ctx, WorkItemTask, "task-boundary", "ws", "Boundary proof", "alice")
	if err != nil {
		t.Fatal(err)
	}

	var typedNil *fakeProofGitReader
	if _, err := s.AssembleDiffFrom(ctx, pack, typedNil, nil); err == nil || !strings.Contains(err.Error(), "git runtime is not installed") {
		t.Fatalf("expected typed-nil AssembleDiffFrom refusal, got %v", err)
	}
	if _, err := s.RunCommandArtifactFrom(ctx, pack, nil, "echo ok", nil); err == nil || !strings.Contains(err.Error(), "git runtime is not installed") {
		t.Fatalf("expected nil RunCommandArtifactFrom refusal, got %v", err)
	}

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "auth.go"), []byte("package auth\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	added := uint32(3)
	reader := &fakeProofGitReader{
		path:     root,
		head:     "abc123",
		changes:  []GitFileChange{{Path: "auth.go", Kind: "modified", Unstaged: true}},
		files:    []GitDiffFile{{Path: "auth.go", Added: &added}},
		diffText: "diff --git a/auth.go b/auth.go\n+package auth\n",
	}
	if id := ProofIdentityFrom(ctx, reader); id == nil || *id == "" {
		t.Fatalf("expected non-empty ProofIdentityFrom, got %v", id)
	}
	out, err := s.AssembleDiffFrom(ctx, pack, reader, nil)
	if err != nil || out.Status != "assembled" || out.FilesChanged == nil || *out.FilesChanged != 1 {
		t.Fatalf("unexpected AssembleDiffFrom result: %+v err=%v", out, err)
	}
	report, err := s.RunPRCheckFrom(ctx, pack, "Update auth", "Changed auth.go", nil, reader, "alice")
	if err != nil || report.HardFail {
		t.Fatalf("unexpected RunPRCheckFrom result: %+v err=%v", report, err)
	}
}
