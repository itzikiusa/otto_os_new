package sessionmanager

import (
	"context"
	"fmt"
	"log/slog"
	"otto/internal/core"
	"otto/internal/gitcmd"
	"otto/internal/gitrun"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
)

// CheckAgentCWD is specifically the agent-credential boundary. Human callers
// do not acquire an invented workspace-root restriction through this method.
func (m *Manager) CheckAgentCWD(ctx context.Context, ws workspaces.Workspace, caller string, cwd *string) error {
	if cwd == nil || strings.TrimSpace(*cwd) == "" {
		return nil
	}
	requested := strings.TrimSpace(*cwd)
	if !filepath.IsAbs(requested) {
		return failure(core.Forbidden, "an agent may only open sessions at an absolute folder")
	}
	want, e := canonicalExisting(requested)
	if e != nil {
		return failure(core.Forbidden, "an agent may not open a session in "+requested)
	}
	bases := []string{ws.RootPath}
	if own, e := m.repo.Get(ctx, caller); e == nil && strings.TrimSpace(own.CWD) != "" {
		bases = append(bases, own.CWD)
	}
	rows, e := m.repo.Pool().Reader.QueryContext(ctx, "SELECT path FROM repos WHERE workspace_id=?", ws.ID)
	if e == nil {
		for rows.Next() {
			var path string
			if e = rows.Scan(&path); e != nil {
				break
			}
			bases = append(bases, path)
		}
		if e == nil {
			e = rows.Err()
		}
		rows.Close()
	}
	if e != nil {
		slog.Warn("agent cwd check: list repos", "workspace", ws.ID, "error", e)
	}
	resolved := []string{}
	for _, base := range bases {
		if real, e := canonicalExisting(base); e == nil {
			resolved = append(resolved, real)
			if pathWithin(want, real) {
				return nil
			}
		}
	}
	if common := m.resolveGitCommonDir(ctx, want); common != "" {
		for _, base := range resolved {
			if m.resolveGitCommonDir(ctx, base) == common {
				return nil
			}
		}
	}
	return failure(core.Forbidden, fmt.Sprintf("an agent may only open sessions inside the workspace, its own folder, a repo registered in this workspace or a worktree of those (not %s)", requested))
}
func canonicalExisting(path string) (string, error) {
	real, e := filepath.EvalSymlinks(path)
	if e != nil {
		return "", e
	}
	return filepath.Abs(real)
}
func (m *Manager) resolveGitCommonDir(ctx context.Context, cwd string) string {
	cmd := gitcmd.HardenedCommand(ctx, "-C", cwd, "rev-parse", "--git-common-dir")
	if m.options.Home != "" {
		cmd.Env = append(cmd.Environ(), "HOME="+m.options.Home)
	}
	out, e := gitrun.Output(ctx, cmd)
	if e != nil {
		return ""
	}
	value := strings.TrimSpace(strings.ToValidUTF8(string(out), "\ufffd"))
	if value == "" {
		return ""
	}
	if !filepath.IsAbs(value) {
		value = filepath.Join(cwd, value)
	}
	if real, e := canonicalExisting(value); e == nil {
		return real
	}
	return value
}
