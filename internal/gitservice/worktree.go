package gitservice

import (
	"context"
	"os"
	"otto/internal/core"
	"path/filepath"
	"strings"
	"time"
)

type WorktreeInfo struct {
	Path         string   `json:"path"`
	Head         string   `json:"head"`
	Branch       *string  `json:"branch"`
	IsMain       bool     `json:"is_main"`
	Locked       bool     `json:"locked"`
	LockReason   *string  `json:"lock_reason"`
	Prunable     bool     `json:"prunable"`
	Dirty        bool     `json:"dirty"`
	DirtyKnown   bool     `json:"dirty_known"`
	Changes      uint32   `json:"changes"`
	Untracked    uint32   `json:"untracked"`
	Upstream     *string  `json:"upstream"`
	Ahead        uint32   `json:"ahead"`
	Behind       uint32   `json:"behind"`
	UpstreamGone bool     `json:"upstream_gone"`
	OnRemote     bool     `json:"on_remote"`
	Base         *string  `json:"base"`
	Unmerged     *uint32  `json:"unmerged"`
	Unpushed     *uint32  `json:"unpushed"`
	Risks        []string `json:"risks,omitempty"`
}

func ParseWorktrees(text string) []WorktreeInfo {
	result := []WorktreeInfo{}
	var current *WorktreeInfo
	flush := func() {
		if current != nil {
			result = append(result, *current)
			current = nil
		}
	}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			flush()
			continue
		}
		if path, ok := strings.CutPrefix(line, "worktree "); ok {
			flush()
			current = &WorktreeInfo{Path: path, IsMain: len(result) == 0}
			continue
		}
		if current == nil {
			continue
		}
		switch {
		case strings.HasPrefix(line, "HEAD "):
			current.Head = strings.TrimSpace(strings.TrimPrefix(line, "HEAD "))
		case strings.HasPrefix(line, "branch "):
			branch := strings.TrimSpace(strings.TrimPrefix(line, "branch "))
			current.Branch = ptr(strings.TrimPrefix(branch, "refs/heads/"))
		case line == "detached":
			current.Branch = nil
		case line == "locked" || strings.HasPrefix(line, "locked "):
			current.Locked = true
			current.LockReason = blank(strings.TrimPrefix(line, "locked"))
		case line == "prunable" || strings.HasPrefix(line, "prunable "):
			current.Prunable = true
		}
	}
	flush()
	return result
}
func blank(value string) *string {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	return &value
}
func WorktreeRoundTrips(path, common string) bool {
	canonical := func(path string) string {
		value, err := filepath.EvalSymlinks(path)
		if err != nil {
			return ""
		}
		absolute, err := filepath.Abs(value)
		if err != nil {
			return ""
		}
		return absolute
	}
	common = canonical(common)
	if common == "" {
		return false
	}
	dot := filepath.Join(path, ".git")
	info, err := os.Lstat(dot)
	if err != nil {
		return false
	}
	if info.IsDir() {
		return canonical(dot) == common
	}
	if !info.Mode().IsRegular() {
		return false
	}
	data, err := os.ReadFile(dot)
	if err != nil {
		return false
	}
	target, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir:")
	if !ok {
		return false
	}
	target = strings.TrimSpace(target)
	if !filepath.IsAbs(target) {
		target = filepath.Join(path, target)
	}
	admin := canonical(target)
	if admin == "" || filepath.Dir(admin) != filepath.Join(common, "worktrees") {
		return false
	}
	back, err := os.ReadFile(filepath.Join(admin, "gitdir"))
	if err != nil {
		return false
	}
	resolved := canonical(strings.TrimSpace(string(back)))
	return resolved != "" && resolved == canonical(dot)
}

var worktreeAdmission = make(chan struct{}, 8)

func (g *LocalGit) Worktrees(ctx context.Context) ([]WorktreeInfo, error) {
	text, err := g.RunRead(ctx, []string{"worktree", "list", "--porcelain"})
	if err != nil {
		return nil, err
	}
	rows := ParseWorktrees(text)
	commonText, commonErr := g.RunRead(ctx, []string{"rev-parse", "--path-format=absolute", "--git-common-dir"})
	common := ""
	if commonErr == nil {
		common = strings.TrimSpace(commonText)
	}
	probeBudget := g.options.WorktreeProbeTimeout
	if probeBudget <= 0 {
		probeBudget = 3 * time.Second
	}
	phaseBudget := g.options.WorktreePhaseTimeout
	if phaseBudget <= 0 {
		phaseBudget = 10 * time.Second
	}
	timer := time.NewTimer(phaseBudget)
	defer timer.Stop()
	type answer struct {
		index int
		dirty bool
		known bool
	}
	answers := make(chan answer, 4)
	pending := []int{}
	for i, row := range rows {
		if !row.Prunable {
			pending = append(pending, i)
		}
	}
	next, running := 0, 0
	for next < len(pending) || running > 0 {
		var admission chan struct{}
		if next < len(pending) && running < 4 {
			admission = worktreeAdmission
		}
		select {
		case <-timer.C:
			return rows, nil
		case <-ctx.Done():
			return rows, ctx.Err()
		case <-g.lifecycle.Done():
			return rows, g.lifecycle.Err()
		case completed := <-answers:
			running--
			if completed.known {
				rows[completed.index].DirtyKnown = true
				rows[completed.index].Dirty = completed.dirty
			}
		case admission <- struct{}{}:
			index := pending[next]
			next++
			running++
			path := rows[index].Path
			g.mu.Lock()
			if g.closed {
				g.mu.Unlock()
				<-worktreeAdmission
				return rows, core.Error{Kind: core.Upstream, Detail: "git service is shutting down"}
			}
			g.commands.Add(1)
			g.mu.Unlock()
			go func(index int, path string) {
				defer g.commands.Done()
				defer func() { <-worktreeAdmission }()
				result := answer{index: index}
				if common != "" && WorktreeRoundTrips(path, common) {
					options := g.options
					options.LocalTimeout = probeBudget
					options.Lifecycle = g.lifecycle
					options.PersonInitiated = false
					git := New(path, options)
					out, err := git.RunRead(g.lifecycle, []string{"status", "--porcelain", "--untracked-files=normal", "--ignore-submodules=dirty"})
					git.Close()
					if err == nil {
						result.known = true
						result.dirty = out != ""
					}
				}
				answers <- result
			}(index, path)
		}
	}
	return rows, nil
}
func (g *LocalGit) WorktreeExists(ctx context.Context, path string) bool {
	text, err := g.Run(ctx, []string{"worktree", "list", "--porcelain"})
	if err != nil {
		return false
	}
	want, _ := filepath.EvalSymlinks(path)
	for _, row := range ParseWorktrees(text) {
		if row.Path == path {
			return true
		}
		canonical, err := filepath.EvalSymlinks(row.Path)
		if err == nil && want != "" && canonical == want {
			return true
		}
	}
	return false
}
func (g *LocalGit) WorktreeForBranch(ctx context.Context, branch string) *string {
	text, err := g.Run(ctx, []string{"worktree", "list", "--porcelain"})
	if err != nil {
		return nil
	}
	for _, row := range ParseWorktrees(text) {
		if row.Branch != nil && *row.Branch == branch {
			return ptr(strings.TrimSpace(row.Path))
		}
	}
	return nil
}
func (g *LocalGit) WorktreeAttach(ctx context.Context, path, branch string) error {
	if err := guardRef(path); err != nil {
		return err
	}
	if err := guardRef(branch); err != nil {
		return err
	}
	_, err := g.Run(ctx, []string{"worktree", "add", "--force", path, branch})
	return err
}
func (g *LocalGit) WorktreeAdd(ctx context.Context, path, branch, base string) error {
	for _, value := range []string{path, branch, base} {
		if err := guardRef(value); err != nil {
			return err
		}
	}
	_, err := g.Run(ctx, []string{"worktree", "add", "--force", "-B", branch, path, base})
	return err
}
func (g *LocalGit) WorktreeAddIfAbsent(ctx context.Context, path, branch, base string) (bool, error) {
	if g.WorktreeExists(ctx, path) {
		return false, nil
	}
	if g.verify(ctx, "refs/heads/"+branch) {
		return true, g.WorktreeAttach(ctx, path, branch)
	}
	for _, value := range []string{path, branch, base} {
		if err := guardRef(value); err != nil {
			return false, err
		}
	}
	_, err := g.Run(ctx, []string{"worktree", "add", "-b", branch, path, base})
	return true, err
}
func (g *LocalGit) WorktreeRemoveChecked(ctx context.Context, path string, force bool) error {
	if err := guardRef(path); err != nil {
		return err
	}
	args := []string{"worktree", "remove"}
	if force {
		args = append(args, "--force", "--force")
	}
	args = append(args, "--", path)
	_, err := g.Run(ctx, args)
	return err
}
func (g *LocalGit) WorktreeRemove(ctx context.Context, path string) error {
	if err := guardRef(path); err != nil {
		return err
	}
	_, _ = g.Run(ctx, []string{"worktree", "remove", "--force", "--force", "--", path})
	return nil
}
func (g *LocalGit) WorktreePrune(ctx context.Context) (string, error) {
	out, err := g.run(ctx, []string{"worktree", "prune", "--verbose"}, nil, nil, localWrite)
	if err != nil {
		return "", err
	}
	text := string(out.stdout)
	if strings.TrimSpace(text) == "" {
		text = string(out.stderr)
	}
	return strings.TrimSpace(text), nil
}
