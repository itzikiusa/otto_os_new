package runtime

import (
	"context"
	"os"
	"otto/internal/swarm"
	"otto/internal/swarmrepo"
	"otto/internal/transcript"
	"path/filepath"
	"strings"
	"testing"
)

func TestActualWorkspaceScratchExplicitRepoAndPrivateHelperWrites(t *testing.T) {
	o, _ := hostFixture(t)
	h, e := NewHost(context.Background(), o)
	if e != nil {
		t.Fatal(e)
	}
	defer h.Close()
	row := swarmrepo.Swarm{ID: "private-swarm"}
	agent := swarmrepo.SwarmAgent{ID: "private-agent"}
	cwd, e := h.EnsureCWDInfo(context.Background(), row, agent, nil)
	expected := transcript.JoinPath(o.DataDir, "swarm", row.ID, agent.ID, "work")
	if e != nil || cwd.Path != expected || cwd.Mode != "scratch" || cwd.Created || cwd.Branch != nil {
		t.Fatal(cwd, e)
	}
	if stat, e := os.Stat(expected); e != nil || !stat.IsDir() {
		t.Fatal(stat, e)
	}
	mode := "repo"
	agent.CWDMode = &mode
	rawOutside := "/private/source-allowed-outside/alias/../repo"
	project := swarmrepo.SwarmProject{ID: "private-project", RepoPath: &rawOutside}
	cwd, e = h.EnsureCWDInfo(context.Background(), row, agent, &project)
	if e != nil || cwd.Path != rawOutside || cwd.Mode != "repo" {
		t.Fatal("source explicit outside repo was cleaned/fenced", cwd, e)
	}
	if _, _, e = h.EnsureIntegrationWorktree(context.Background(), row, swarmrepo.SwarmProject{}); e == nil {
		t.Fatal("missing repo accepted")
	}
	path, branch := h.AgentWorktree(row, agent, project)
	dir, expectedBranch := swarm.AgentWorktreeNames(row.ID, agent.ID, project.ID)
	if path != transcript.JoinPath(o.DataDir, "swarm", row.ID, agent.ID, dir) || branch != expectedBranch {
		t.Fatal(path, branch)
	}
	private := t.TempDir()
	InstallHelper(private, "private-helper", "#!/bin/sh\n")
	stat, e := os.Stat(filepath.Join(private, "private-helper"))
	if e != nil || stat.Mode().Perm() != 0755 {
		t.Fatal(stat, e)
	}
	exclude := filepath.Join(private, "info", "exclude")
	if e = os.MkdirAll(filepath.Dir(exclude), 0700); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(exclude, []byte("existing-without-newline"), 0600); e != nil {
		t.Fatal(e)
	}
	if e = appendExcludeLines(exclude); e != nil {
		t.Fatal(e)
	}
	if e = appendExcludeLines(exclude); e != nil {
		t.Fatal(e)
	}
	bytes, e := os.ReadFile(exclude)
	if e != nil {
		t.Fatal(e)
	}
	for _, name := range swarm.HelperNames() {
		if strings.Count(string(bytes), "/"+name+"\n") != 1 {
			t.Fatal(string(bytes))
		}
	}
}
