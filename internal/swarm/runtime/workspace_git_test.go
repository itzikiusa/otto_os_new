//go:build !otto_git_plugin_only

package runtime

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"otto/internal/gitcmd"
	"otto/internal/gitservice"
	"otto/internal/swarm"
	"otto/internal/swarmrepo"
)

// Root alone runs native git, always in this private repository with user/system
// configuration disabled. It never opens an existing repository or provider.
func TestWorkspaceActualPrivateGitIsolationPinningAndHelpers(t *testing.T) {
	if os.Getenv("OTTO_SWARM_TEST_GIT") != "1" {
		t.Skip("root-owned private git acceptance; set OTTO_SWARM_TEST_GIT=1")
	}
	o, _ := hostFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	repo := t.TempDir()
	t.Logf("private git fixture test_pid=%d started_utc=%s HOME=%q DataDir=%q repo=%q", os.Getpid(), time.Now().UTC().Format(time.RFC3339Nano), o.Home, o.DataDir, repo)
	run := func(args ...string) string {
		t.Helper()
		cmd := gitcmd.HardenedCommand(ctx, args...)
		cmd.Dir = repo
		gitcmd.TestHermetic(cmd)
		cmd.Env = append(cmd.Env, "HOME="+o.Home)
		bytes, e := cmd.CombinedOutput()
		if e != nil {
			t.Fatalf("private git %v: %v %s", args, e, bytes)
		}
		return string(bytes)
	}
	run("init", "-q", "--initial-branch=main")
	run("config", "user.name", "Private Fixture")
	run("config", "user.email", "private@example.invalid")
	if e := os.WriteFile(filepath.Join(repo, "base.txt"), []byte("private base\n"), 0600); e != nil {
		t.Fatal(e)
	}
	run("add", "base.txt")
	run("commit", "-qm", "private initial")
	o.GitOptions = gitservice.Options{Environment: []string{"HOME=" + o.Home, "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1"}}
	h, e := NewHost(ctx, o)
	if e != nil {
		t.Fatal(e)
	}
	defer h.Close()
	row, e := o.Repository.CreateSwarm(ctx, swarmrepo.NewSwarm{WorkspaceID: "w", Name: "private", Config: json.RawMessage(`{}`), CreatedBy: "u"})
	if e != nil {
		t.Fatal(e)
	}
	project, e := o.Repository.CreateProject(ctx, swarmrepo.NewProject{SwarmID: row.ID, WorkspaceID: "w", Name: "project", RepoPath: &repo, CreatedBy: "u"})
	if e != nil {
		t.Fatal(e)
	}
	agent, e := o.Repository.CreateAgent(ctx, swarmrepo.NewAgent{SwarmID: row.ID, WorkspaceID: "w", Name: "Dev", Provider: "claude", CreatedBy: "u"})
	if e != nil {
		t.Fatal(e)
	}
	sibling, e := o.Repository.CreateAgent(ctx, swarmrepo.NewAgent{SwarmID: row.ID, WorkspaceID: "w", Name: "Other", Provider: "claude", CreatedBy: "u"})
	if e != nil {
		t.Fatal(e)
	}
	agents := []swarmrepo.SwarmAgent{agent, sibling}
	var wg sync.WaitGroup
	out := make([]CWDInfo, 2)
	errs := make([]error, 2)
	for i := range out {
		wg.Add(1)
		go func(i int) { defer wg.Done(); out[i], errs[i] = h.EnsureCWDInfo(ctx, row, agents[i], &project) }(i)
	}
	wg.Wait()
	if errs[0] != nil || errs[1] != nil || out[0].Mode != "worktree" || out[1].Mode != "worktree" || out[0].Path == out[1].Path || out[0].Branch == nil || out[0].IntegrationBranch == nil || !out[0].Created || !out[1].Created {
		t.Fatal(out, errs)
	}
	reused, e := h.EnsureCWDInfo(ctx, row, agent, &project)
	if e != nil || reused.Path != out[0].Path || reused.Created {
		t.Fatal("existing agent worktree was recreated", reused, e)
	}
	pinned, e := o.Repository.GetProject(ctx, project.ID)
	if e != nil || pinned.IntegrationBranch == nil || *pinned.IntegrationBranch != *out[0].IntegrationBranch {
		t.Fatal(pinned, e)
	}
	second, e := o.Repository.CreateProject(ctx, swarmrepo.NewProject{SwarmID: row.ID, WorkspaceID: "w", Name: "second", RepoPath: &repo, CreatedBy: "u"})
	if e != nil {
		t.Fatal(e)
	}
	other, e := h.EnsureCWDInfo(ctx, row, agent, &second)
	if e != nil || other.Mode != "worktree" || other.Path == out[0].Path || other.Branch == nil || *other.Branch == *out[0].Branch {
		t.Fatal(other, e)
	}
	if e = h.ProvisionAgent(ctx, row, &project, agent, swarm.RenderIdentity(row, agent, nil, nil, &project, nil), out[0].Path); e != nil {
		t.Fatal(e)
	}
	for _, name := range swarm.HelperNames() {
		info, e := os.Stat(filepath.Join(out[0].Path, name))
		if e != nil || info.Mode().Perm() != 0755 {
			t.Fatal(name, info, e)
		}
	}
	status := run("status", "--porcelain", "--untracked-files=all")
	if strings.TrimSpace(status) != "" {
		t.Fatal("primary checkout changed", status)
	}
	if strings.TrimSpace(run("branch", "--show-current")) != "main" {
		t.Fatal("primary branch changed")
	}
	git := gitservice.New(out[0].Path, o.GitOptions)
	defer git.Close()
	excluded, e := git.RunRead(ctx, []string{"status", "--porcelain", "--untracked-files=all"})
	if e != nil {
		t.Fatal(e)
	}
	for _, name := range swarm.HelperNames() {
		if strings.Contains(excluded, name) {
			t.Fatal("helper would leak into commit", excluded)
		}
	}
}
