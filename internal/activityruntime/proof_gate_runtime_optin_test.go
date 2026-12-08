//go:build activity_proof_runtime && (darwin || linux) && !otto_git_plugin_only

package activityruntime

// Coordinator-only: actual private hardened Git and explicit shell commands.
// Workers do not execute this tag. Every filesystem effect stays under TempDir.
import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/events"
	"otto/internal/gitcmd"
	"otto/internal/gitservice"
	"otto/internal/proof"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func runtimeProofGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := gitcmd.HardenedStdCommand(args...)
	gitcmd.TestHermetic(cmd)
	cmd.Dir = dir
	out, e := cmd.CombinedOutput()
	if e != nil {
		t.Fatalf("private git %v: %v %s", args, e, out)
	}
	return strings.TrimSpace(string(out))
}
func runtimeProofSetup(t *testing.T) (ProofGateOptions, sessionmodel.Session, gitservice.Repo, string) {
	t.Helper()
	o, s := proofGateFixture(t)
	root, home := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("OTTO_PROOF_AUTO_TEST", "")
	runtimeProofGit(t, root, "init", "-q")
	runtimeProofGit(t, root, "config", "user.email", "proof@example.invalid")
	runtimeProofGit(t, root, "config", "user.name", "Private Proof")
	if e := os.WriteFile(filepath.Join(root, "code.txt"), []byte("before\n"), 0600); e != nil {
		t.Fatal(e)
	}
	runtimeProofGit(t, root, "add", "code.txt")
	runtimeProofGit(t, root, "commit", "-qm", "private base")
	if e := os.WriteFile(filepath.Join(root, "code.txt"), []byte("after\n"), 0600); e != nil {
		t.Fatal(e)
	}
	_, e := s.Writer.Exec(`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at)VALUES('u','u','x','U',0,'2026-01-01T00:00:00Z');INSERT INTO workspaces(id,name,root_path,created_at)VALUES('w','Private',?,'2026-01-01T00:00:00Z')`, t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	repo, e := o.GitStore.CreateRepo(context.Background(), gitservice.NewRepo{WorkspaceID: "w", Name: "actual", Path: root})
	if e != nil {
		t.Fatal(e)
	}
	session, e := sessionsrepo.New(s).Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: "w", Kind: sessionmodel.Agent, Provider: "fixture-not-started", Title: "Actual proof session", CWD: root, CreatedBy: "u", Meta: json.RawMessage(`{"source":"goal_loop","loop_id":"loop"}`)})
	if e != nil {
		t.Fatal(e)
	}
	o.Environment = []string{"HOME=" + home, "PATH=/usr/bin:/bin", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1"}
	o.GitOptions = gitservice.Options{GitBinary: "/usr/bin/git", Environment: append([]string{}, o.Environment...)}
	return o, session, repo, root
}
func TestRuntimeSessionProofActualDefaultOffDiffParentConfigAndWarning(t *testing.T) {
	o, session, repo, root := runtimeProofSetup(t)
	ctx := context.Background()
	parent, e := o.Proof.Gate(ctx, proof.WorkItemGoalLoop, "loop", "w", "loop", "u")
	if e != nil {
		t.Fatal(e)
	}
	command := "printf 'unexpected default-on' > default-off-marker"
	if e = o.Proof.Repository().SetRepoProofConfig(ctx, repo.ID, proof.RepoProofConfig{RequireTest: true, TestCmd: &command}); e != nil {
		t.Fatal(e)
	}
	sub := o.Events.Subscribe()
	defer sub.Close()
	g, e := NewProofGate(o)
	if e != nil {
		t.Fatal(e)
	}
	defer g.Close(ctx)
	g.GateSession(ctx, session)
	p, e := o.Proof.Repository().FindByWorkItem(ctx, proof.WorkItemSession, session.ID)
	if e != nil || p == nil {
		t.Fatalf("actualpack %+v %v", p, e)
	}
	if p.ParentPackID == nil || *p.ParentPackID != parent.ID || p.RepoID == nil || *p.RepoID != repo.ID {
		t.Fatalf("realparent/repolink %+v", p)
	}
	arts, e := o.Proof.Repository().ListArtifacts(ctx, p.ID)
	if e != nil {
		t.Fatal(e)
	}
	diff := false
	for _, a := range arts {
		if a.Kind == proof.ArtifactCommand {
			t.Fatal("defaultOFF executedtests")
		}
		diff = diff || a.Kind == proof.ArtifactDiff
	}
	if !diff {
		t.Fatal("actualdirtydiff was not assembled")
	}
	if _, e = os.Stat(filepath.Join(root, "default-off-marker")); !os.IsNotExist(e) {
		t.Fatal("source defaultOFF sideeffect", e)
	}
	notice := false
	for {
		event, e := sub.TryRecv()
		if e != nil {
			break
		}
		if n, ok := event.(events.Notice); ok {
			notice = n.Level == "warn" && n.Title == "Tasks done — proof incomplete" && strings.Contains(n.Body, session.Title)
		}
	}
	if !notice {
		t.Fatal("actual partial/missing warning not published", p.Status)
	}
}
func TestRuntimeSessionProofActualDeclaredCommandAndRecompute(t *testing.T) {
	o, session, repo, root := runtimeProofSetup(t)
	ctx := context.Background()
	o.Environment = append(o.Environment, "OTTO_PROOF_AUTO_TEST=true")
	t.Setenv("OTTO_PROOF_AUTO_TEST", "true")
	command := "printf 'declared ran' > declared-marker; printf 'actual proof output'"
	if e := o.Proof.Repository().SetRepoProofConfig(ctx, repo.ID, proof.RepoProofConfig{RequireTest: true, TestCmd: &command}); e != nil {
		t.Fatal(e)
	}
	g, e := NewProofGate(o)
	if e != nil {
		t.Fatal(e)
	}
	defer g.Close(ctx)
	g.GateSession(ctx, session)
	p, e := o.Proof.Repository().FindByWorkItem(ctx, proof.WorkItemSession, session.ID)
	if e != nil || p == nil {
		t.Fatal(p, e)
	}
	data, e := os.ReadFile(filepath.Join(root, "declared-marker"))
	if e != nil || string(data) != "declared ran" {
		t.Fatalf("declaredcommanddidnotrun %s %v", data, e)
	}
	arts, e := o.Proof.Repository().ListArtifacts(ctx, p.ID)
	if e != nil {
		t.Fatal(e)
	}
	found := false
	for _, a := range arts {
		if a.Kind == proof.ArtifactCommand {
			found = a.Title == command && a.Status == proof.ArtifactPassed && a.ContentRef != nil && strings.Contains(*a.ContentRef, "actual proof output")
		}
	}
	if !found {
		t.Fatalf("actualcommandartifact absent %+v", arts)
	}
	if p.Status == proof.StatusMissing {
		t.Fatal("packnotrecomputed", p.Status)
	}
}
func TestRuntimeSessionProofQueueCloseJoinsCapturedActualGit(t *testing.T) {
	o, session, _, root := runtimeProofSetup(t)
	entered, release := filepath.Join(root, "git-entered"), filepath.Join(root, "git-release")
	wrapper := filepath.Join(root, "private-git-proxy")
	script := "#!/bin/sh\nprintf entered > '" + entered + "'\nwhile [ ! -f '" + release + "' ]; do sleep 0.02; done\nexec /usr/bin/git \"$@\"\n"
	if e := os.WriteFile(wrapper, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = os.WriteFile(release, []byte("release"), 0600) })
	o.GitOptions.GitBinary = wrapper
	g, e := NewProofGate(o)
	if e != nil {
		t.Fatal(e)
	}
	defer func() {
		_ = os.WriteFile(release, []byte("release"), 0600)
		cleanup, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		if err := g.Close(cleanup); err != nil {
			t.Errorf("private owner cleanup: %v", err)
		}
	}()
	if e = g.QueueSession(session); e != nil {
		t.Fatal(e)
	}
	deadline := time.Now().Add(4 * time.Second)
	for {
		if _, e = os.Stat(entered); e == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("actualgitnotadmitted")
		}
		time.Sleep(5 * time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if e = g.Close(ctx); e != nil {
		_ = os.WriteFile(release, []byte("release"), 0600)
		t.Fatalf("Close did notcancel/joincapturedGit: %v", e)
	}
	if e = g.QueueSession(session); e == nil {
		t.Fatal("retiredowneradmitted")
	}
	if e = o.Store.Reader.Ping(); e != nil {
		t.Fatal("borrowedStoreclosed", e)
	}
}
