package runtime

import (
	"context"
	"log/slog"
	"os"
	"strings"
	"unicode/utf8"

	"otto/internal/core"
	"otto/internal/keyedlocks"
	"otto/internal/swarm"
	"otto/internal/swarmrepo"
	"otto/internal/transcript"
	"otto/internal/workspacehttp"
)

type CWDInfo struct {
	Path, Mode                string
	Created                   bool
	Branch, IntegrationBranch *string
}

var integrationLocks = keyedlocks.New[string]()

func (h *Host) swarmBase(swarm, agent string) string {
	return transcript.JoinPath(h.options.DataDir, "swarm", swarm, agent)
}
func (h *Host) AgentWorktree(row swarmrepo.Swarm, agent swarmrepo.SwarmAgent, project swarmrepo.SwarmProject) (string, string) {
	dir, branch := swarm.AgentWorktreeNames(row.ID, agent.ID, project.ID)
	return transcript.JoinPath(h.swarmBase(row.ID, agent.ID), dir), branch
}
func (h *Host) IntegrationWorktreePath(swarm, project string) string {
	return transcript.JoinPath(h.options.DataDir, "swarm", swarm, project, "_integration", "wt")
}
func (h *Host) expandTilde(path string) string {
	if path == "~" {
		return h.options.Home
	}
	if strings.HasPrefix(path, "~/") {
		return strings.TrimRight(h.options.Home, "/") + "/" + path[2:]
	}
	return path
}
func (h *Host) localGit(ctx context.Context, path string) SwarmGitWorktree {
	return h.gitHost.OpenWorktree(ctx, path)
}
func (h *Host) EnsureIntegrationWorktree(parent context.Context, row swarmrepo.Swarm, project swarmrepo.SwarmProject) (string, string, error) {
	ctx, release, e := h.admitOperation(parent)
	if e != nil {
		return "", "", e
	}
	defer release()
	return h.ensureIntegrationWorktree(ctx, row, project)
}
func (h *Host) ensureIntegrationWorktree(ctx context.Context, row swarmrepo.Swarm, project swarmrepo.SwarmProject) (string, string, error) {
	lock, e := integrationLocks.Lock(ctx, project.ID)
	if e != nil {
		return "", "", e
	}
	defer lock.Close()
	if project.RepoPath == nil {
		return "", "", core.Error{Kind: core.Invalid, Detail: "project has no repo_path"}
	}
	repo := h.expandTilde(*project.RepoPath)
	branch := swarm.IntegrationBranchName(row, project)
	path := h.IntegrationWorktreePath(row.ID, project.ID)
	git := h.localGit(ctx, repo)
	defer git.Close()
	base, e := git.CurrentBranch(ctx)
	if e != nil {
		base = "HEAD"
	}
	if _, e = git.WorktreeAddIfAbsent(ctx, path, branch, base); e != nil {
		return "", "", e
	}
	if project.IntegrationBranch == nil || strings.TrimSpace(*project.IntegrationBranch) == "" {
		_, _ = h.options.Repository.UpdateProject(ctx, project.ID, swarmrepo.ProjectPatch{IntegrationBranch: nullablePointer(&branch)})
	}
	return path, branch, nil
}
func (h *Host) EnsureCWDInfo(parent context.Context, row swarmrepo.Swarm, agent swarmrepo.SwarmAgent, project *swarmrepo.SwarmProject) (CWDInfo, error) {
	ctx, release, e := h.admitOperation(parent)
	if e != nil {
		return CWDInfo{}, e
	}
	defer release()
	return h.ensureCWDInfo(ctx, row, agent, project)
}
func (h *Host) ensureCWDInfo(ctx context.Context, row swarmrepo.Swarm, agent swarmrepo.SwarmAgent, project *swarmrepo.SwarmProject) (CWDInfo, error) {
	var repo *string
	if project != nil && project.RepoPath != nil {
		path := h.expandTilde(*project.RepoPath)
		repo = &path
	}
	mode := swarm.CWDMode(row, agent, repo != nil)
	if mode == "repo" && repo != nil {
		return CWDInfo{Path: *repo, Mode: mode}, nil
	}
	if mode == "worktree" && repo != nil && project != nil {
		_, integration, e := h.ensureIntegrationWorktree(ctx, row, *project)
		if e != nil {
			slog.Warn("swarm integration worktree failed; scratch fallback", "error", e)
			return h.scratchInfo(row, agent), nil
		}
		path, branch := h.AgentWorktree(row, agent, *project)
		git := h.localGit(ctx, *repo)
		defer git.Close()
		created, e := git.WorktreeAddIfAbsent(ctx, path, branch, integration)
		if e == nil {
			return CWDInfo{Path: path, Mode: mode, Created: created, Branch: &branch, IntegrationBranch: &integration}, nil
		}
		slog.Warn("swarm worktree add failed; scratch fallback", "error", e)
	}
	return h.scratchInfo(row, agent), nil
}
func (h *Host) scratchInfo(row swarmrepo.Swarm, agent swarmrepo.SwarmAgent) CWDInfo {
	path := transcript.JoinPath(h.swarmBase(row.ID, agent.ID), "work")
	_ = os.MkdirAll(path, 0777)
	return CWDInfo{Path: path, Mode: "scratch"}
}

// ProvisionAgent uses the actual shared engine/root that the manager's launch
// injection consumes. Source provisioning and helper writes are best-effort.
func (h *Host) ProvisionAgent(parent context.Context, row swarmrepo.Swarm, project *swarmrepo.SwarmProject, agent swarmrepo.SwarmAgent, identity, cwd string) error {
	ctx, release, e := h.admitOperation(parent)
	if e != nil {
		return e
	}
	defer release()
	skills := swarm.ResolveSkills(row, project, agent)
	config := workspacehttp.ContextConfig{Skills: &skills, Soul: agent.SoulName, ExtraContextMD: identity, IncludeMemory: true, References: []string{}, Artifacts: []string{}}
	_, _, _ = h.options.Contexts.Provision(ctx, config, cwd, agent.Provider, &h.options.Home)
	for _, name := range swarm.HelperNames() {
		body, ok := swarm.HelperBody(name)
		if !ok {
			panic("missing embedded Swarm helper: " + name)
		}
		InstallHelper(cwd, name, body)
	}
	h.excludeHelpers(ctx, cwd)
	return nil
}
func InstallHelper(cwd, name, body string) {
	path := transcript.JoinPath(cwd, name)
	if os.WriteFile(path, []byte(body), 0666) == nil {
		_ = os.Chmod(path, 0755)
	}
}
func (h *Host) ExcludeHelpers(parent context.Context, cwd string) {
	ctx, release, e := h.admitOperation(parent)
	if e != nil {
		return
	}
	defer release()
	h.excludeHelpers(ctx, cwd)
}
func (h *Host) excludeHelpers(ctx context.Context, cwd string) {
	git := h.localGit(ctx, cwd)
	defer git.Close()
	out, e := git.RunRead(ctx, []string{"rev-parse", "--git-path", "info/exclude"})
	if e != nil {
		return
	}
	rel := strings.TrimSpace(out)
	if rel != "" {
		_ = appendExcludeLines(transcript.JoinPath(cwd, rel))
	}
}
func appendExcludeLines(path string) error {
	bytes, e := os.ReadFile(path)
	cur := ""
	if e == nil && utf8.Valid(bytes) {
		cur = string(bytes)
	}
	have := map[string]struct{}{}
	for _, line := range strings.Split(cur, "\n") {
		have[strings.TrimSpace(line)] = struct{}{}
	}
	missing := []string{}
	for _, name := range swarm.HelperNames() {
		line := "/" + name
		if _, ok := have[line]; !ok {
			missing = append(missing, line)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	if parent := transcript.ParentPath(path); parent != nil {
		if e = os.MkdirAll(*parent, 0777); e != nil {
			return e
		}
	}
	add := ""
	if cur != "" && !strings.HasSuffix(cur, "\n") {
		add = "\n"
	}
	add += "# Otto swarm agent helpers (never commit)\n"
	for _, line := range missing {
		add += line + "\n"
	}
	return os.WriteFile(path, []byte(cur+add), 0666)
}
