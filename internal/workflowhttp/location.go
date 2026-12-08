package workflowhttp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"otto/internal/workflows"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
)

func (h *Handler) location(ctx context.Context, ws workspaces.Workspace, raw json.RawMessage, allow bool) error {
	neutral := isNeutralLocator(h.o.RepoLocator)
	repos, e := h.o.RepoLocator.ListAllRepos(ctx)
	if e != nil {
		return e
	}
	var input map[string]json.RawMessage
	_ = json.Unmarshal(raw, &input)
	text := func(m map[string]json.RawMessage, k string) string {
		var v string
		_ = json.Unmarshal(m[k], &v)
		return strings.TrimSpace(v)
	}
	registered := func(id string) error {
		for _, r := range repos {
			if r.ID == id {
				return nil
			}
		}
		return invalid("repo '" + id + "' is not a registered repo")
	}
	if id := text(input, "repo_id"); id != "" {
		if neutral {
			return invalid((&NeutralGitRefusalError{Operation: "repo_id"}).Error())
		}
		if e = registered(id); e != nil {
			return e
		}
	}
	check := func(path string) error {
		return ensurePath(ctx, ws.RootPath, repos, path, allow, h.o.RepoLocator, h.o.Home)
	}
	if wd := text(input, "working_directory"); wd != "" {
		for _, p := range strings.Split(wd, ",") {
			if p = strings.TrimSpace(p); p != "" {
				if e = check(p); e != nil {
					return e
				}
			}
		}
	}
	entries := workflows.ParseRepoEntries(input["repos"])
	if neutral && len(entries) > 0 {
		return invalid((&NeutralGitRefusalError{Operation: "repos"}).Error())
	}
	for _, entry := range entries {
		known := false
		for _, repo := range repos {
			known = known || repo.ID == entry.Repo || repo.Name == entry.Repo
		}
		if !known {
			if strings.HasPrefix(entry.Repo, "/") || strings.HasPrefix(entry.Repo, "~") || strings.HasPrefix(entry.Repo, ".") {
				if e = check(entry.Repo); e != nil {
					return e
				}
			} else {
				return invalid(fmt.Sprintf("repo '%s' is not a registered repo — name a registered repo by its name or id, or give its absolute path", entry.Repo))
			}
		}
		if entry.RepoID != nil {
			if e = registered(*entry.RepoID); e != nil {
				return e
			}
		}
		if entry.Kind == "worktree" {
			if e = check(entry.Name); e != nil {
				return e
			}
		}
		if entry.Worktree != nil {
			if e = check(*entry.Worktree); e != nil {
				return e
			}
		}
	}
	return nil
}
func canonical(path string) string {
	v, e := filepath.EvalSymlinks(path)
	if e == nil {
		return v
	}
	return path
}
func noParent(path string) bool {
	for _, v := range strings.Split(filepath.ToSlash(path), "/") {
		if v == ".." {
			return false
		}
	}
	return true
}
func ensurePath(ctx context.Context, root string, repos []RepoRef, raw string, allow bool, locator RepoLocator, capturedHome *string) error {
	path := strings.TrimSpace(raw)
	if strings.HasPrefix(path, "~/") || path == "~" {
		home, e := os.UserHomeDir()
		if capturedHome != nil {
			home, e = *capturedHome, nil
		}
		if e == nil {
			path = filepath.Join(home, strings.TrimPrefix(strings.TrimPrefix(path, "~"), "/"))
		}
	}
	fail := func(s string) error {
		if allow {
			s += " — a folder outside registered repos must already exist, be a directory, contain no '..', and not be the filesystem root; otherwise a run may only work in a repo registered in Otto (any workspace) or this workspace's root folder (" + root + ")"
		}
		return invalid(s)
	}
	if !filepath.IsAbs(path) {
		return fail("working directory '" + raw + "' must be an absolute path")
	}
	target, e := filepath.EvalSymlinks(path)
	existed := e == nil
	if e != nil {
		if !noParent(path) {
			return fail("working directory '" + raw + "' may not contain '..'")
		}
		base := path
		rest := []string{}
		for {
			if c, e := filepath.EvalSymlinks(base); e == nil {
				target = c
				break
			}
			parent := filepath.Dir(base)
			if parent == base {
				target = base
				break
			}
			rest = append(rest, filepath.Base(base))
			base = parent
		}
		for i := len(rest) - 1; i >= 0; i-- {
			target = filepath.Join(target, rest[i])
		}
	}
	if within(canonical(root), target) {
		return nil
	}
	matches := func(path string) bool {
		for _, repo := range repos {
			if within(canonical(repo.Path), path) {
				return true
			}
		}
		return false
	}
	if matches(target) {
		return nil
	}
	common, e := locator.CommonDir(ctx, target)
	if e == nil && strings.TrimSpace(common) != "" && matches(filepath.Dir(strings.TrimSpace(common))) {
		return nil
	}
	if allow && existed && target != "/" && isDir(target) && noParent(path) {
		return nil
	}
	if allow {
		return fail("working directory '" + raw + "' is not a registered repo or an existing host directory")
	}
	return fail("working directory '" + raw + "' is not a registered repo — a run may only work in a repo registered in Otto (any workspace) or this workspace's root folder (" + root + ")")
}
