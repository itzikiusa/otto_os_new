//go:build proof_runtime && (darwin || linux) && !otto_git_plugin_only

package proof

// Coordinator-only concrete hardened Git and shared verification process gates.
import (
	"context"
	"os"
	"otto/internal/gitcmd"
	"otto/internal/gitservice"
	"path/filepath"
	"strings"
	"testing"
)

func proofGitFixture(t *testing.T) (*gitservice.LocalGit, string) {
	t.Helper()
	root := t.TempDir()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	proofFixtureGit(t, root, "init", "-q")
	proofFixtureGit(t, root, "config", "user.email", "proof@example.invalid")
	proofFixtureGit(t, root, "config", "user.name", "Proof")
	git := gitservice.New(root, gitservice.Options{Environment: []string{"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1"}})
	t.Cleanup(git.Close)
	return git, root
}
func proofFixtureGit(t *testing.T, root string, args ...string) string {
	t.Helper()
	cmd := gitcmd.HardenedStdCommand(args...)
	gitcmd.TestHermetic(cmd)
	cmd.Dir = root
	cmd.Env = append(cmd.Env, "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(args, err, string(out))
	}
	return strings.TrimSpace(string(out))
}
func proofWrite(t *testing.T, root, name string, data []byte) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, name), data, 0600); err != nil {
		t.Fatal(err)
	}
}
func TestSourceProofActualCommandTracksCommitAndDirtyBinaryContent(t *testing.T) {
	ctx := context.Background()
	git, root := proofGitFixture(t)
	proofWrite(t, root, "app.bin", []byte{0, 1, 2})
	proofFixtureGit(t, root, "add", ".")
	proofFixtureGit(t, root, "commit", "-qm", "base")
	base := proofFixtureGit(t, root, "rev-parse", "HEAD")
	proofWrite(t, root, "app.bin", []byte{0, 3, 4})
	proofFixtureGit(t, root, "commit", "-qam", "A")
	s, _, _ := proofFixture(t)
	pack, err := s.Gate(ctx, WorkItemTask, "task", "ws", "proof", "root")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.AssembleDiff(ctx, pack, git, &base); err != nil {
		t.Fatal(err)
	}
	if _, err = s.RunCommandArtifact(ctx, pack, git, "echo cargo test", nil); err != nil {
		t.Fatal(err)
	}
	p, err := s.RecomputeAndEmit(ctx, pack.ID)
	if err != nil || p.Status != StatusPassed {
		t.Fatal(p, err)
	}
	proofWrite(t, root, "app.bin", []byte{0, 5, 6})
	proofFixtureGit(t, root, "commit", "-qam", "B")
	if _, err = s.AssembleDiff(ctx, pack, git, &base); err != nil {
		t.Fatal(err)
	}
	p, err = s.RecomputeAndEmit(ctx, pack.ID)
	if err != nil || p.Status != StatusPartial {
		t.Fatal(p, err)
	}
	if _, err = s.RunCommandArtifact(ctx, pack, git, "echo cargo test", nil); err != nil {
		t.Fatal(err)
	}
	p, err = s.RecomputeAndEmit(ctx, pack.ID)
	if err != nil || p.Status != StatusPassed {
		t.Fatal(p, err)
	}
	clean := ProofIdentity(ctx, git)
	proofWrite(t, root, "app.bin", []byte{0, 7, 8})
	dirty := ProofIdentity(ctx, git)
	if clean == nil || dirty == nil || *clean == *dirty {
		t.Fatal("clean/dirty identity")
	}
	proofWrite(t, root, "app.bin", []byte{0, 9, 8})
	next := ProofIdentity(ctx, git)
	if next == nil || *next == *dirty {
		t.Fatal("dirty binary identity")
	}
	if _, err = s.AssembleDiff(ctx, pack, git, &base); err != nil {
		t.Fatal(err)
	}
	p, err = s.RecomputeAndEmit(ctx, pack.ID)
	if err != nil || p.Status != StatusPartial {
		t.Fatal(p, err)
	}
	if _, err = s.RunCommandArtifact(ctx, pack, git, "printf changed > app.bin # cargo test", nil); err != nil {
		t.Fatal(err)
	}
	arts, err := s.Repository().ListArtifactsMeta(ctx, pack.ID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, a := range arts {
		if strings.HasPrefix(a.Title, "printf changed") {
			value, ok := meta(a, "proof_identity")
			found = ok && value == nil
		}
	}
	if !found {
		t.Fatal("mutating command certified identity")
	}
	if err = s.Repository().Waive(ctx, pack.ID, "root", "explicit exception"); err != nil {
		t.Fatal(err)
	}
	p, err = s.RecomputeAndEmit(ctx, pack.ID)
	if err != nil || p.Status != StatusWaived {
		t.Fatal(p, err)
	}
}
func TestSourceProofActualAssembleDiffReportsOutcome(t *testing.T) {
	ctx := context.Background()
	s, _, _ := proofFixture(t)
	pack, err := s.Gate(ctx, WorkItemTask, "task", "ws", "proof", "root")
	if err != nil {
		t.Fatal(err)
	}
	plain := gitservice.New(t.TempDir(), gitservice.Options{})
	defer plain.Close()
	out, err := s.AssembleDiff(ctx, pack, plain, nil)
	if err != nil || out.Status != "not_a_repo" {
		t.Fatal(out, err)
	}
	git, root := proofGitFixture(t)
	proofWrite(t, root, "a.txt", []byte("one\n"))
	proofFixtureGit(t, root, "add", ".")
	proofFixtureGit(t, root, "commit", "-qm", "base")
	out, err = s.AssembleDiff(ctx, pack, git, nil)
	if err != nil || out.Status != "no_changes" {
		t.Fatal(out, err)
	}
	proofWrite(t, root, "a.txt", []byte("two\n"))
	out, err = s.AssembleDiff(ctx, pack, git, nil)
	if err != nil || out.Status != "assembled" || out.FilesChanged == nil || *out.FilesChanged != 1 {
		t.Fatal(out, err)
	}
	bad := "no-such-base"
	out, err = s.AssembleDiff(ctx, pack, git, &bad)
	if err != nil || out.Status != "diff_failed" || len(out.Commands) == 0 {
		t.Fatal(out, err)
	}
}
