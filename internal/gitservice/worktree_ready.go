package gitservice

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"otto/internal/core"
)

const (
	WorktreeIncludeFile = ".worktreeinclude"
	WorktreeCopyCap     = 100 * 1024 * 1024
	WorktreeSetupKey    = "worktree_setup"
	worktreeSetupBudget = 600 * time.Second
	worktreeOutputTail  = 4000
)

type WorktreePrepared struct {
	Copied  uint32   `json:"copied"`
	Cloned  []string `json:"cloned"`
	Linked  []string `json:"linked"`
	Skipped []string `json:"skipped"`
	Setup   *string  `json:"setup,omitempty"`
}

type WorktreeSetupResult struct {
	Name       string `json:"name"`
	Command    string `json:"command"`
	OK         bool   `json:"ok"`
	ExitCode   *int   `json:"exit_code"`
	Output     string `json:"output"`
	DurationMS int64  `json:"duration_ms"`
}

func ParseWorktreeInclude(text string) (copyPatterns, clonePatterns []string) {
	cloning := false
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		switch {
		case line == "" || strings.HasPrefix(line, "#"):
		case line == "[clone]":
			cloning = true
		case line == "[copy]":
			cloning = false
		case cloning:
			clonePatterns = append(clonePatterns, line)
		default:
			copyPatterns = append(copyPatterns, line)
		}
	}
	return copyPatterns, clonePatterns
}

func isInsideCheckout(rel string) bool {
	trimmed := strings.TrimSuffix(rel, "/")
	if trimmed == "" || strings.HasPrefix(trimmed, "/") || strings.Contains(trimmed, "\\") {
		return false
	}
	for _, seg := range strings.Split(trimmed, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

func siblingWorktreePath(repoPath, branch string) string {
	parent := filepath.Dir(repoPath)
	base := filepath.Base(repoPath)
	var slug strings.Builder
	for _, r := range branch {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-' {
			slug.WriteRune(r)
		} else {
			slug.WriteByte('-')
		}
	}
	cleaned := strings.Trim(slug.String(), "-.")
	if cleaned == "" {
		cleaned = "worktree"
	}
	return filepath.Join(parent, base+"-"+cleaned)
}

func (g *LocalGit) WorktreeCreate(ctx context.Context, branch string, base *string) (WorktreeInfo, error) {
	startRef := "HEAD"
	if base != nil && strings.TrimSpace(*base) != "" {
		startRef = strings.TrimSpace(*base)
	}
	plan := NormalizeGitPlanWithOptionalSeam(ctx, g.options.PlanNormalizer, GitPlanInput{BranchName: branch, BaseRef: startRef})
	branch = strings.TrimSpace(plan.BranchName)
	if branch == "" {
		return WorktreeInfo{}, invalid("branch name must not be empty")
	}
	if err := guardRef(branch); err != nil {
		return WorktreeInfo{}, err
	}
	if check, err := g.raw(ctx, []string{"check-ref-format", "--branch", branch}, nil, nil, localRead); err != nil {
		return WorktreeInfo{}, err
	} else if check.code != 0 {
		return WorktreeInfo{}, invalid(fmt.Sprintf("%q is not a valid branch name", branch))
	}
	if strings.TrimSpace(plan.BaseRef) != "" {
		startRef = strings.TrimSpace(plan.BaseRef)
	}
	if err := guardRef(startRef); err != nil {
		return WorktreeInfo{}, err
	}
	if g.BranchExists(ctx, branch) {
		return WorktreeInfo{}, core.Error{Kind: core.Conflict, Detail: "branch " + branch + " already exists"}
	}
	slug := sanitizeWorktreeSlug(plan.WorktreeSlug)
	dst := filepath.Join(filepath.Dir(g.path), filepath.Base(g.path)+"-"+slug)
	if _, err := os.Lstat(dst); err == nil {
		return WorktreeInfo{}, core.Error{Kind: core.Conflict, Detail: dst + " already exists"}
	}
	if _, err := g.Run(ctx, []string{"worktree", "add", "-b", branch, dst, startRef}); err != nil {
		return WorktreeInfo{}, err
	}
	want, err := filepath.EvalSymlinks(dst)
	if err != nil {
		want = dst
	}
	rows, err := g.Worktrees(ctx)
	if err != nil {
		return WorktreeInfo{}, err
	}
	for _, row := range rows {
		got, sErr := filepath.EvalSymlinks(row.Path)
		if sErr != nil {
			got = row.Path
		}
		if got == want {
			return row, nil
		}
	}
	return WorktreeInfo{}, core.Error{Kind: core.Internal, Detail: "the new worktree is missing from git worktree list"}
}

func (g *LocalGit) includedPaths(ctx context.Context, patterns []string) []string {
	if len(patterns) == 0 {
		return nil
	}
	args := []string{"ls-files", "--others", "--ignored", "--directory", "--no-empty-directory"}
	for _, p := range patterns {
		args = append(args, "--exclude="+p)
	}
	out, err := g.RunRead(ctx, args)
	if err != nil {
		return nil
	}
	var res []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if isInsideCheckout(line) {
			res = append(res, line)
		}
	}
	return res
}

func copySingleFile(src, dst string) (uint64, error) {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return 0, err
	}
	in, err := os.Open(src)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return 0, err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode().Perm())
	if err != nil {
		return 0, err
	}
	n, cpErr := io.Copy(out, in)
	closeErr := out.Close()
	if cpErr != nil {
		return 0, cpErr
	}
	return uint64(n), closeErr
}

func (g *LocalGit) PrepareWorktree(ctx context.Context, dst string) WorktreePrepared {
	prep := WorktreePrepared{
		Cloned:  []string{},
		Linked:  []string{},
		Skipped: []string{},
	}
	raw, err := os.ReadFile(filepath.Join(g.path, WorktreeIncludeFile))
	if err != nil {
		return prep
	}
	copyPats, clonePats := ParseWorktreeInclude(string(raw))
	var copiedBytes uint64
	for _, rel := range g.includedPaths(ctx, copyPats) {
		trimmed := strings.TrimSuffix(rel, "/")
		srcPath := filepath.Join(g.path, trimmed)
		dstPath := filepath.Join(dst, trimmed)
		info, sErr := os.Lstat(srcPath)
		if sErr != nil || !info.Mode().IsRegular() {
			continue
		}
		if copiedBytes+uint64(info.Size()) > WorktreeCopyCap {
			prep.Skipped = append(prep.Skipped, trimmed+": over the 100 MB copy limit")
			continue
		}
		n, cErr := copySingleFile(srcPath, dstPath)
		if cErr != nil {
			prep.Skipped = append(prep.Skipped, trimmed+": "+cErr.Error())
			continue
		}
		copiedBytes += n
		prep.Copied++
	}
	for _, rel := range g.includedPaths(ctx, clonePats) {
		trimmed := strings.TrimSuffix(rel, "/")
		srcPath := filepath.Join(g.path, trimmed)
		dstPath := filepath.Join(dst, trimmed)
		if _, sErr := os.Lstat(srcPath); sErr != nil {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
			prep.Skipped = append(prep.Skipped, trimmed+": "+err.Error())
			continue
		}
		cp := exec.CommandContext(ctx, "/bin/cp", "-c", "-R", srcPath, dstPath)
		if cp.Run() == nil {
			prep.Cloned = append(prep.Cloned, trimmed)
		} else if os.Symlink(srcPath, dstPath) == nil {
			prep.Linked = append(prep.Linked, trimmed)
		} else {
			prep.Skipped = append(prep.Skipped, trimmed+": clone and symlink failed")
		}
	}
	return prep
}

func RunWorktreeSetup(ctx context.Context, name, command, dir string, onLine func(string)) WorktreeSetupResult {
	started := time.Now()
	runCtx, cancel := context.WithTimeout(ctx, worktreeSetupBudget)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "/bin/sh", "-c", command)
	cmd.Dir = dir
	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.Stderr = pw
	var tail strings.Builder
	if err := cmd.Start(); err != nil {
		_ = pw.Close()
		_ = pr.Close()
		return WorktreeSetupResult{
			Name:       name,
			Command:    command,
			OK:         false,
			Output:     err.Error(),
			DurationMS: time.Since(started).Milliseconds(),
		}
	}
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		scanner := bufio.NewScanner(pr)
		scanner.Buffer(make([]byte, 0, 16*1024), 256*1024)
		for scanner.Scan() {
			line := scanner.Text()
			if onLine != nil {
				onLine(line)
			}
			tail.WriteString(line)
			tail.WriteByte('\n')
		}
	}()
	waitErr := cmd.Wait()
	_ = pw.Close()
	<-readDone
	_ = pr.Close()
	outStr := tail.String()
	if len(outStr) > worktreeOutputTail {
		outStr = outStr[len(outStr)-worktreeOutputTail:]
	}
	var code *int
	if cmd.ProcessState != nil {
		c := cmd.ProcessState.ExitCode()
		code = &c
	}
	return WorktreeSetupResult{
		Name:       name,
		Command:    command,
		OK:         waitErr == nil,
		ExitCode:   code,
		Output:     outStr,
		DurationMS: time.Since(started).Milliseconds(),
	}
}
