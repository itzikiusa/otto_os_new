package gitservice

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const worktreeInspectBudget = 20 * time.Second

func porcelainCounts(text string) (uint32, uint32) {
	var changes, untracked uint32
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimRight(line, "\r")
		if len(line) < 3 {
			continue
		}
		if strings.HasPrefix(line, "??") {
			untracked++
		} else if !strings.HasPrefix(line, "!!") {
			changes++
		}
	}
	return changes, untracked
}

func parseTrackCounts(track string) (uint32, uint32) {
	var ahead, behind uint32
	for _, part := range strings.Split(track, ",") {
		part = strings.TrimSpace(part)
		if rest, ok := strings.CutPrefix(part, "ahead "); ok {
			if n, err := strconv.ParseUint(strings.TrimSpace(rest), 10, 32); err == nil {
				ahead = uint32(n)
			}
		} else if rest, ok := strings.CutPrefix(part, "behind "); ok {
			if n, err := strconv.ParseUint(strings.TrimSpace(rest), 10, 32); err == nil {
				behind = uint32(n)
			}
		}
	}
	return ahead, behind
}

func pluralCount(n uint32, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

func removalRisks(w *WorktreeInfo) []string {
	var out []string
	if w.IsMain || w.Prunable {
		return out
	}
	if !w.DirtyKnown {
		out = append(out, "its status is unknown (git status failed), so Otto can't tell what it holds")
	}
	if w.Changes > 0 {
		out = append(out, pluralCount(w.Changes, "uncommitted change", "uncommitted changes"))
	}
	if w.Untracked > 0 {
		out = append(out, pluralCount(w.Untracked, "untracked file", "untracked files"))
	}
	if w.Unpushed != nil && *w.Unpushed > 0 {
		commits := pluralCount(*w.Unpushed, "commit", "commits")
		switch {
		case w.Branch == nil:
			out = append(out, commits+" on a detached HEAD that no branch or remote holds — removal orphans them")
		case w.Base != nil:
			out = append(out, fmt.Sprintf("%s not pushed to any remote and not in %s", commits, *w.Base))
		default:
			out = append(out, commits+" not pushed to any remote")
		}
	}
	if w.Locked {
		if w.LockReason != nil {
			out = append(out, fmt.Sprintf("it is locked (%s)", *w.LockReason))
		} else {
			out = append(out, "it is locked")
		}
	}
	return out
}

func ownedAdminDir(path, common string) string {
	if common == "" || !WorktreeRoundTrips(path, common) {
		return ""
	}
	dot := filepath.Join(path, ".git")
	info, err := os.Lstat(dot)
	if err != nil {
		return ""
	}
	if info.IsDir() {
		if resolved, err := filepath.EvalSymlinks(dot); err == nil {
			return resolved
		}
		return dot
	}
	data, err := os.ReadFile(dot)
	if err != nil {
		return ""
	}
	target, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir:")
	if !ok {
		return ""
	}
	target = strings.TrimSpace(target)
	if !filepath.IsAbs(target) {
		target = filepath.Join(path, target)
	}
	resolved, err := filepath.EvalSymlinks(target)
	if err != nil {
		return ""
	}
	return resolved
}

func (g *LocalGit) revListCount(ctx context.Context, args []string) *uint32 {
	out, err := g.RunRead(ctx, append([]string{"rev-list", "--count"}, args...))
	if err != nil {
		return nil
	}
	n, err := strconv.ParseUint(strings.TrimSpace(out), 10, 32)
	if err != nil {
		return nil
	}
	v := uint32(n)
	return &v
}

func (g *LocalGit) enrichWorktree(ctx context.Context, w *WorktreeInfo) {
	out, _ := g.RunRead(ctx, []string{"for-each-ref", "--format=%(refname)%00%(upstream:short)%00%(upstream:track,nobracket)%00%(symref)", "refs/heads", "refs/remotes"})
	type trackRow struct {
		upstream string
		track    string
	}
	tracking := map[string]trackRow{}
	remoteRefs := []string{}
	originHead := ""
	for _, line := range strings.Split(out, "\n") {
		if line == "" {
			continue
		}
		parts := strings.Split(line, "\x00")
		if len(parts) < 4 {
			continue
		}
		full, up, track, symref := parts[0], parts[1], parts[2], parts[3]
		if name, ok := strings.CutPrefix(full, "refs/heads/"); ok {
			tracking[name] = trackRow{upstream: up, track: track}
		} else if full == "refs/remotes/origin/HEAD" {
			if b, ok := strings.CutPrefix(strings.TrimSpace(symref), "refs/remotes/origin/"); ok && b != "" {
				originHead = b
			}
		} else if short, ok := strings.CutPrefix(full, "refs/remotes/"); ok && !strings.HasSuffix(short, "/HEAD") {
			remoteRefs = append(remoteRefs, short)
		}
	}
	baseName := originHead
	if baseName == "" {
		for _, cand := range []string{"main", "master", "develop", "trunk"} {
			if _, ok := tracking[cand]; ok {
				baseName = cand
				break
			}
		}
	}
	if baseName == "" {
		for _, cand := range []string{"origin/main", "origin/master"} {
			for _, r := range remoteRefs {
				if r == cand {
					baseName = strings.TrimPrefix(cand, "origin/")
					break
				}
			}
			if baseName != "" {
				break
			}
		}
	}
	var baseRef *string
	if baseName != "" {
		remoteBase := "origin/" + baseName
		hasRemote := false
		for _, r := range remoteRefs {
			if r == remoteBase {
				hasRemote = true
				break
			}
		}
		if hasRemote {
			baseRef = ptr(remoteBase)
		} else if _, ok := tracking[baseName]; ok {
			baseRef = ptr(baseName)
		}
	}
	w.Base = baseRef
	if !w.Prunable && w.Head != "" {
		if w.Branch != nil {
			branch := *w.Branch
			if row, ok := tracking[branch]; ok && row.upstream != "" {
				w.Upstream = ptr(row.upstream)
				w.UpstreamGone = strings.TrimSpace(row.track) == "gone"
				w.Ahead, w.Behind = parseTrackCounts(row.track)
			}
			suffix := "/" + branch
			onRemote := w.Upstream != nil && !w.UpstreamGone
			if !onRemote {
				for _, r := range remoteRefs {
					if strings.HasSuffix(r, suffix) {
						onRemote = true
						break
					}
				}
			}
			w.OnRemote = onRemote
		}
		isBase := w.Branch != nil && baseName != "" && *w.Branch == baseName
		if baseRef != nil && !isBase {
			w.Unmerged = g.revListCount(ctx, []string{*baseRef + ".." + w.Head})
		}
		skipUnpushed := w.Upstream != nil && !w.UpstreamGone && w.Ahead == 0
		if skipUnpushed {
			zero := uint32(0)
			w.Unpushed = &zero
		} else if w.Branch == nil {
			w.Unpushed = g.revListCount(ctx, []string{w.Head, "--not", "--branches", "--remotes"})
		} else if baseRef != nil {
			w.Unpushed = g.revListCount(ctx, []string{w.Head, "--not", "--remotes", *baseRef})
		} else {
			w.Unpushed = g.revListCount(ctx, []string{w.Head, "--not", "--remotes"})
		}
	}
	w.Risks = removalRisks(w)
}

func (g *LocalGit) WorktreeInspect(ctx context.Context, path string) (WorktreeInfo, bool, error) {
	if path == "" {
		return WorktreeInfo{}, false, invalid("worktree path must not be empty")
	}
	text, err := g.RunRead(ctx, []string{"worktree", "list", "--porcelain"})
	if err != nil {
		return WorktreeInfo{}, false, err
	}
	rows := ParseWorktrees(text)
	idx := -1
	for i := range rows {
		if rows[i].Path == path {
			idx = i
			break
		}
	}
	if idx < 0 {
		if want, err := filepath.EvalSymlinks(path); err == nil && want != "" {
			for i := range rows {
				if got, err := filepath.EvalSymlinks(rows[i].Path); err == nil && got == want {
					idx = i
					break
				}
			}
		}
	}
	if idx < 0 {
		return WorktreeInfo{}, false, invalid("'" + path + "' is not a worktree of this repo")
	}
	w := rows[idx]
	admin := ""
	if !w.Prunable {
		commonText, commonErr := g.RunRead(ctx, []string{"rev-parse", "--path-format=absolute", "--git-common-dir"})
		if commonErr == nil {
			admin = ownedAdminDir(w.Path, strings.TrimSpace(commonText))
		}
		if admin != "" {
			options := g.options
			options.LocalTimeout = worktreeInspectBudget
			options.Lifecycle = g.lifecycle
			options.PersonInitiated = false
			child := New(w.Path, options)
			out, statusErr := child.RunRead(ctx, []string{"status", "--porcelain", "--untracked-files=normal", "--ignore-submodules=dirty"})
			child.Close()
			if statusErr == nil {
				c, u := porcelainCounts(out)
				w.Changes = c
				w.Untracked = u
				w.Dirty = c+u > 0
				w.DirtyKnown = true
			}
		}
	}
	g.enrichWorktree(ctx, &w)
	if admin != "" {
		if info, err := os.Stat(filepath.Join(admin, "modules")); err == nil && info.IsDir() {
			w.Risks = append(w.Risks, "it contains initialized submodules")
		}
	}
	return w, admin != "", nil
}
