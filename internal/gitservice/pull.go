package gitservice

import (
	"context"
	"strings"
)

type PullOutcome struct {
	Output          string   `json:"output"`
	ConflictedFiles []string `json:"conflicted_files"`
}

func (g *LocalGit) PullOutcomeMode(ctx context.Context, mode string, credential *TransportCredential) (PullOutcome, error) {
	result := PullOutcome{ConflictedFiles: []string{}}
	flag := ""
	switch mode {
	case "merge":
		flag = "--no-rebase"
	case "rebase":
		flag = "--rebase"
	case "ff_only":
		flag = "--ff-only"
	default:
		return result, invalid("unknown pull mode")
	}
	out, err := g.remoteRaw(ctx, []string{"pull", flag}, credential)
	if err != nil {
		return result, err
	}
	result.Output = combinedOutput(out)
	if out.code == 0 {
		return result, nil
	}
	paths, _ := g.ConflictedPaths(g.lifecycle)
	combined := string(out.stdout) + "\n" + string(out.stderr)
	if len(paths) > 0 && (strings.Contains(combined, "CONFLICT") || strings.Contains(combined, "Automatic merge failed") || g.OperationInProgress() != nil) {
		result.ConflictedFiles = paths
		return result, nil
	}
	return result, classifyError(string(out.stderr), string(out.stdout), out.code)
}
func (g *LocalGit) PullAutostashMode(ctx context.Context, mode string, credential *TransportCredential) (PullOutcome, *string, error) {
	dirty, err := g.Run(ctx, []string{"status", "--porcelain", "--ignore-submodules=dirty"})
	if err != nil {
		return PullOutcome{}, nil, err
	}
	if strings.TrimSpace(dirty) == "" {
		out, err := g.PullOutcomeMode(ctx, mode, credential)
		return out, nil, err
	}
	sha, err := g.stashUnique(ctx, "otto: automatic recovery backup")
	if err != nil {
		return PullOutcome{}, nil, err
	}
	if sha == nil {
		return PullOutcome{}, nil, invalid("nothing to stash — the working tree has no local changes")
	}
	out, err := g.PullOutcomeMode(g.lifecycle, mode, credential)
	if err == nil {
		if len(out.ConflictedFiles) == 0 {
			return out, g.popAfterMerge(g.lifecycle, *sha), nil
		}
		return out, ptr("The pull stopped with conflicts. Your uncommitted changes stay stashed — resolve the conflicts and commit, then restore them from `git stash list`."), nil
	}
	origin, _ := g.CurrentBranch(g.lifecycle)
	if origin == "HEAD" {
		origin, _ = g.ResolveCommit(g.lifecycle, "HEAD")
	}
	return out, nil, g.restoreAutostash(g.lifecycle, err, *sha, origin)
}
