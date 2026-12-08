package mutation

import (
	"context"
	"errors"
	"os/exec"
	"strings"
)

func stashCommand(req request) (command, error) {
	if req.Hooks == "configured" {
		return command{}, errors.New("stash does not run configured hooks")
	}
	if req.Operation == "stash_save" {
		return command{args: []string{"stash", "push", "--include-untracked"}, localOnly: true}, nil
	}
	if (len(req.SHA) != 40 && len(req.SHA) != 64) ||
		strings.Trim(req.SHA, "0123456789abcdef") != "" {
		return command{}, errors.New("stash apply requires a full lowercase object id")
	}
	// Both restore modes apply the immutable object. The host owns stash
	// membership and the journaled removal after a clean explicit pop.
	return command{
		args:      []string{"-c", "merge.conflictStyle=diff3", "stash", "apply", req.SHA},
		localOnly: true,
	}, nil
}

func stashResult(ctx context.Context, operation, stdout, stderr string, err error) result {
	// Stash can update the index, worktree and reflog in one command. A late
	// lock error cannot prove the write never started. Truncated diagnostics
	// could also hide a conflict that must keep the stash entry.
	if len(stdout) == diagnosticCap || len(stderr) == diagnosticCap {
		return result{Outcome: "unknown"}
	}
	var exit *exec.ExitError
	if err != nil &&
		(ctx.Err() != nil || !errors.As(err, &exit) || exit.ExitCode() < 0 || strings.Contains(stderr, "index.lock")) {
		return result{Outcome: "unknown"}
	}
	if operation == "stash_save" {
		if err == nil {
			if strings.Contains(stdout, "No local changes to save") || strings.Contains(stderr, "No local changes to save") {
				return result{Outcome: "no_changes"}
			}
			return result{Outcome: "applied"}
		}
	} else {
		conflicted := strings.Contains(stdout, "CONFLICT")
		if err == nil || conflicted {
			return result{Outcome: "stash_applied", Conflicted: &conflicted}
		}
	}
	code := exit.ExitCode()
	return result{Outcome: "exited", Code: &code, Stderr: &stderr, Stdout: &stdout}
}
