package gitservice

import (
	"context"
	"errors"
	"fmt"
	"otto/internal/core"
	"strings"
	"time"
)

func (g *LocalGit) Discard(ctx context.Context, paths []string, keepStaged bool) error {
	if len(paths) == 0 {
		return invalid("no paths to discard")
	}
	want := map[string]bool{}
	for _, path := range paths {
		if err := guardPath(path); err != nil {
			return err
		}
		want[path] = true
	}
	status, err := g.StatusFull(ctx)
	if err != nil {
		return err
	}
	restore, remove, worktree := []string{}, []string{}, []string{}
	for _, change := range status.Changes {
		if !want[change.Path] {
			continue
		}
		if keepStaged {
			switch change.Kind {
			case "untracked":
				remove = append(remove, change.Path)
			case "conflicted":
			default:
				if change.Unstaged {
					worktree = append(worktree, change.Path)
				}
			}
			continue
		}
		switch change.Kind {
		case "untracked", "added":
			remove = append(remove, change.Path)
		case "renamed":
			restore = append(restore, change.Path)
			if change.OrigPath != nil {
				restore = append(restore, *change.OrigPath)
			}
		default:
			restore = append(restore, change.Path)
		}
	}
	if len(restore)+len(remove)+len(worktree) == 0 {
		return core.Error{Kind: core.Conflict, Detail: "nothing to discard — none of these files has changes any more; refresh"}
	}
	if len(restore) > 0 {
		if err := g.paths(ctx, []string{"restore", "--staged", "--worktree", "--source=HEAD"}, restore); err != nil {
			return err
		}
	}
	if len(worktree) > 0 {
		if err := g.paths(ctx, []string{"restore", "--worktree"}, worktree); err != nil {
			return err
		}
	}
	if len(remove) > 0 {
		_ = g.paths(ctx, []string{"reset", "-q"}, remove)
		for _, batch := range argvBatches(remove, 256*1024) {
			args := []string{"--literal-pathspecs", "clean", "-fdq", "--"}
			args = append(args, batch...)
			if err := g.locked(ctx, args, nil); err != nil {
				return err
			}
		}
	}
	return nil
}
func argvBatches(paths []string, maxBytes int) [][]string {
	batches := [][]string{}
	start, size := 0, 0
	for i, path := range paths {
		cost := len(path) + 1
		if i > start && size+cost > maxBytes {
			batches = append(batches, paths[start:i])
			start = i
			size = 0
		}
		size += cost
	}
	if start < len(paths) {
		batches = append(batches, paths[start:])
	}
	return batches
}
func (g *LocalGit) CommitOnly(ctx context.Context, message string, paths []string) (string, error) {
	if strings.TrimSpace(message) == "" {
		return "", invalid("empty commit message")
	}
	if len(paths) == 0 {
		return "", invalid("no paths to commit")
	}
	for _, path := range paths {
		if err := guardPath(path); err != nil {
			return "", err
		}
	}
	args := []string{"--literal-pathspecs", "commit", "-m", message, "--only", "--"}
	args = append(args, paths...)
	if err := g.locked(ctx, args, nil); err != nil {
		return "", err
	}
	return g.RevParse(ctx, "HEAD")
}
func (g *LocalGit) CreateBranch(ctx context.Context, name string, start *string, checkout bool) error {
	if err := guardRef(name); err != nil {
		return err
	}
	explicit := start != nil && *start != ""
	if explicit {
		if err := guardRef(*start); err != nil {
			return err
		}
	}
	args := []string{"branch", "--end-of-options", name}
	if checkout {
		args = []string{"checkout", "-b", name, "--end-of-options"}
	}
	if !explicit && g.verify(ctx, "refs/remotes/origin/"+name) {
		if checkout {
			args = []string{"checkout", "-b", name, "--track", "origin/" + name}
		} else {
			args = []string{"branch", "--track", "--end-of-options", name, "origin/" + name}
		}
	} else {
		if !checkout && g.canUseInstalledLocalRefs() {
			req := InstalledLocalRefReq{Operation: "create_branch", Name: name}
			if explicit {
				req.StartPoint = *start
			}
			if dispatched, err := g.options.InstalledLocalRefs(ctx, g, req); dispatched {
				return err
			}
		}
		if explicit {
			args = append(args, *start)
		}
	}
	_, err := g.Run(ctx, args)
	return err
}
func (g *LocalGit) canUseInstalledLocalRefs() bool {
	return g.options.InstalledLocalRefs != nil && g.options.GitBinary == "git" &&
		len(g.options.Environment) == 0 && g.options.LocalTimeout == 30*time.Second && g.options.StdoutLimit == StdoutCeiling
}
func (g *LocalGit) DeleteBranch(ctx context.Context, name string, force bool) error {
	option := "-d"
	if force {
		option = "-D"
	}
	_, err := g.Run(ctx, []string{"branch", option, "--end-of-options", name})
	return err
}
func (g *LocalGit) RenameBranch(ctx context.Context, from, to string) error {
	if g.canUseInstalledLocalRefs() && guardRef(from) == nil && guardRef(to) == nil {
		if dispatched, err := g.options.InstalledLocalRefs(ctx, g, InstalledLocalRefReq{Operation: "rename_branch", From: from, Name: to}); dispatched {
			return err
		}
	}
	_, err := g.Run(ctx, []string{"branch", "-m", "--end-of-options", from, to})
	return err
}
func (g *LocalGit) CreateTag(ctx context.Context, name, sha string, message *string) error {
	annotated := message != nil && *message != ""
	if g.canUseInstalledLocalRefs() && guardRef(name) == nil && isFullHexSHA40(sha) {
		req := InstalledLocalRefReq{Operation: "create_tag", Name: name, SHA: sha}
		if annotated {
			req.Operation = "create_annotated_tag"
			req.Message = *message
		}
		if dispatched, err := g.options.InstalledLocalRefs(ctx, g, req); dispatched {
			return err
		}
	}
	args := []string{"tag"}
	if annotated {
		args = append(args, "-a", "-m", *message)
	}
	args = append(args, "--end-of-options", name, sha)
	_, err := g.Run(ctx, args)
	return err
}
func (g *LocalGit) DeleteTag(ctx context.Context, name string) error {
	if g.canUseInstalledLocalRefs() && guardRef(name) == nil {
		if dispatched, err := g.options.InstalledLocalRefs(ctx, g, InstalledLocalRefReq{Operation: "delete_tag", Name: name}); dispatched {
			return err
		}
	}
	_, err := g.Run(ctx, []string{"tag", "-d", "--end-of-options", name})
	return err
}
func (g *LocalGit) CherryPick(ctx context.Context, sha string) error {
	if err := guardRef(sha); err != nil {
		return err
	}
	return g.opConflictAsResult(ctx, []string{"cherry-pick", "--end-of-options", sha})
}
func (g *LocalGit) Revert(ctx context.Context, sha string) error {
	if err := guardRef(sha); err != nil {
		return err
	}
	return g.opConflictAsResult(ctx, []string{"revert", "--no-edit", "--end-of-options", sha})
}

type StashInfo struct {
	Index   uint32   `json:"index"`
	Ref     string   `json:"ref"`
	SHA     string   `json:"sha"`
	Parents []string `json:"parents"`
	Date    string   `json:"date"`
	Message string   `json:"message"`
	Branch  *string  `json:"branch"`
}

func (g *LocalGit) retryRaw(ctx context.Context, args []string) (commandResult, error) {
	for attempt := 1; attempt <= 3; attempt++ {
		out, err := g.raw(ctx, args, nil, nil, localWrite)
		if err != nil {
			return out, err
		}
		if out.code == 0 || attempt == 3 || !strings.Contains(string(out.stderr), "index.lock") {
			return out, nil
		}
		timer := time.NewTimer(time.Duration(attempt*300) * time.Millisecond)
		select {
		case <-timer.C:
		case <-g.lifecycle.Done():
			timer.Stop()
			return out, g.lifecycle.Err()
		}
	}
	panic("unreachable")
}
func (g *LocalGit) StashSave(ctx context.Context) (string, error) {
	if g.canUseInstalledStash() {
		if dispatched, err := g.options.InstalledStash(ctx, g, InstalledStashReq{Operation: "stash_save"}); dispatched {
			return "", err
		}
	}
	out, err := g.retryRaw(ctx, []string{"stash", "push", "--include-untracked"})
	if err != nil {
		return "", err
	}
	if out.code != 0 {
		return "", classifyError(string(out.stderr), string(out.stdout), out.code)
	}
	if strings.Contains(string(out.stdout)+string(out.stderr), "No local changes to save") {
		return "", invalid("nothing to stash — the working tree has no local changes")
	}
	return strings.TrimSpace(string(out.stdout)), nil
}
func (g *LocalGit) StashPop(ctx context.Context) (string, error) {
	out, err := g.retryRaw(ctx, []string{"stash", "pop"})
	if err != nil {
		return "", err
	}
	if out.code == 0 || strings.Contains(string(out.stdout), "CONFLICT") {
		return strings.TrimSpace(string(out.stdout)), nil
	}
	return "", classifyError(string(out.stderr), string(out.stdout), out.code)
}
func (g *LocalGit) StashList(ctx context.Context) ([]StashInfo, error) {
	if err := g.recoverPendingStashes(ctx); err != nil {
		return nil, err
	}
	out, err := g.RunRead(ctx, []string{"stash", "list", "--pretty=format:%gd%x1f%H%x1f%P%x1f%aI%x1f%gs"})
	if err != nil {
		return nil, err
	}
	return ParseStashList(out), nil
}
func ParseStashList(text string) []StashInfo {
	result := []StashInfo{}
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Split(line, "\x1f")
		if len(fields) < 5 {
			continue
		}
		selector := strings.TrimSpace(fields[0])
		index := uint32(0)
		_, _ = fmt.Sscanf(selector, "stash@{%d}", &index)
		message := strings.TrimSpace(fields[4])
		var branch *string
		for _, prefix := range []string{"On ", "WIP on "} {
			if rest, ok := strings.CutPrefix(message, prefix); ok {
				if value, _, ok := strings.Cut(rest, ":"); ok {
					branch = ptr(value)
				}
			}
		}
		parents := append([]string{}, strings.Fields(fields[2])...)
		result = append(result, StashInfo{Index: index, Ref: selector, SHA: strings.TrimSpace(fields[1]), Parents: parents, Date: strings.TrimSpace(fields[3]), Message: message, Branch: branch})
	}
	return result
}
func (g *LocalGit) stashMember(ctx context.Context, sha string) error {
	list, err := g.StashList(ctx)
	if err != nil {
		return err
	}
	for _, entry := range list {
		if entry.SHA == sha {
			return nil
		}
	}
	return invalid("stash " + sha + " no longer exists")
}
func (g *LocalGit) StashApply(ctx context.Context, sha string, index bool) (string, error) {
	if err := g.stashMember(ctx, sha); err != nil {
		return "", err
	}
	if !index && g.canUseInstalledStash() && isLowerHexSHA40(sha) {
		if dispatched, err := g.options.InstalledStash(ctx, g, InstalledStashReq{Operation: "stash_apply", SHA: sha}); dispatched {
			return "", err
		}
	}
	args := []string{"stash", "apply"}
	if index {
		args = append(args, "--index")
	}
	args = append(args, sha)
	out, err := g.retryRaw(ctx, args)
	if err != nil {
		return "", err
	}
	if out.code == 0 || strings.Contains(string(out.stdout), "CONFLICT") || (index && strings.Contains(string(out.stderr), "CONFLICT")) {
		if index {
			return strings.TrimSpace(string(out.stdout) + "\n" + string(out.stderr)), nil
		}
		return strings.TrimSpace(string(out.stdout)), nil
	}
	return "", classifyError(string(out.stderr), string(out.stdout), out.code)
}
func (g *LocalGit) stashUnique(ctx context.Context, label string) (*string, error) {
	marker := label + " " + core.NewID()
	out, err := g.retryRaw(ctx, []string{"stash", "push", "--include-untracked", "-m", marker})
	if err != nil {
		return nil, err
	}
	if out.code != 0 {
		return nil, classifyError(string(out.stderr), string(out.stdout), out.code)
	}
	if strings.Contains(string(out.stdout)+string(out.stderr), "No local changes to save") {
		return nil, nil
	}
	list, err := g.StashList(ctx)
	if err != nil {
		return nil, err
	}
	for _, entry := range list {
		if strings.HasSuffix(entry.Message, marker) {
			return ptr(entry.SHA), nil
		}
	}
	return nil, core.Error{Kind: core.Conflict, Detail: "automatic stash changed before it could be identified — inspect git stash list before continuing"}
}

type CheckoutOutcome struct {
	Stashed       bool `json:"stashed"`
	PopConflicted bool `json:"pop_conflicted"`
}

func (g *LocalGit) CheckoutAutostash(ctx context.Context, branch string, create bool) (CheckoutOutcome, error) {
	if err := guardRef(branch); err != nil {
		return CheckoutOutcome{}, err
	}
	dirty, err := g.Run(ctx, []string{"status", "--porcelain", "--ignore-submodules=dirty"})
	if err != nil {
		return CheckoutOutcome{}, err
	}
	var ours *string
	if strings.TrimSpace(dirty) != "" {
		ours, err = g.stashUnique(ctx, "otto: branch-switch recovery backup")
		if err != nil {
			return CheckoutOutcome{}, err
		}
	}
	if err := g.checkoutStock(ctx, branch, create); err != nil {
		if ours != nil {
			if _, restoreErr := g.StashApply(ctx, *ours, true); restoreErr != nil {
				var domain core.Error
				if errors.As(err, &domain) && domain.Kind == core.Conflict {
					domain.Detail += " — your changes are kept in `git stash list`"
					return CheckoutOutcome{}, domain
				}
			}
		}
		return CheckoutOutcome{}, err
	}
	if ours == nil {
		return CheckoutOutcome{}, nil
	}
	if err := g.stashMember(ctx, *ours); err != nil {
		return CheckoutOutcome{}, err
	}
	args := []string{"stash", "apply", "--index", *ours}
	out, err := g.retryRaw(ctx, args)
	if err != nil {
		return CheckoutOutcome{}, err
	}
	if out.code == 0 {
		return CheckoutOutcome{Stashed: true}, nil
	}
	if strings.Contains(string(out.stdout)+string(out.stderr), "CONFLICT") {
		return CheckoutOutcome{Stashed: true, PopConflicted: true}, nil
	}
	problem := classifyError(string(out.stderr), string(out.stdout), out.code)
	var domain core.Error
	line := problem.Error()
	if errors.As(problem, &domain) {
		line = domain.Detail
	}
	return CheckoutOutcome{}, core.Error{Kind: core.Conflict, Detail: "switched to " + branch + ", but restoring your stashed changes failed: " + line + " — your stash is retained; run `git stash pop --index`"}
}
