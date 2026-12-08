package gitservice

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"otto/internal/core"
)

// InstalledCommitReq describes an unsigned, hook-free local commit eligible
// for the verified installed Git RC6 worker (--mutations).
type InstalledCommitReq struct {
	Message string
	Amend   bool
	Sign    *bool
}

// InstalledCommit runs only after host authorization and message validation.
// A true return value consumes the write, including when the acknowledgment is lost.
type InstalledCommit func(context.Context, *LocalGit, InstalledCommitReq) (string, bool, error)

func (g *LocalGit) canUseInstalledCommit() bool {
	return g.options.InstalledCommit != nil && g.options.GitBinary == "git" &&
		len(g.options.Environment) == 0 && g.options.LocalTimeout == 30*time.Second && g.options.StdoutLimit == StdoutCeiling
}

// AllowsInstalledCommit rejects explicit or configured signing, commit hooks,
// custom core.hooksPath, missing repository identity, unborn HEAD, active
// merge/rebase/cherry-pick/revert/bisect state, promisor repos, filters, and
// submodules so those lifecycles remain host-owned.
func (g *LocalGit) AllowsInstalledCommit(ctx context.Context, sign *bool) bool {
	if sign != nil && *sign {
		return false
	}
	if !g.verify(ctx, "HEAD") {
		return false
	}
	dotGit := filepath.Join(g.path, ".git")
	for _, stateFile := range []string{"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "rebase-merge", "rebase-apply", "BISECT_LOG"} {
		if _, err := os.Lstat(filepath.Join(dotGit, stateFile)); !os.IsNotExist(err) {
			return false
		}
	}
	cfgOut, err := g.raw(ctx, []string{"config", "--get-regexp", `^(extensions\.partialclone|remote\..*\.promisor|filter\..*\.(clean|smudge|process)|submodule\.recurse|commit\.gpgsign|commit\.template|gpg\.format|gpg\.program|user\.signingkey)$`}, nil, nil, localRead)
	if err != nil || cfgOut.code != 1 {
		return false
	}
	if g.hasConfiguredHooksPath(ctx) {
		return false
	}
	hooksDir := filepath.Join(dotGit, "hooks")
	for _, hook := range []string{"pre-commit", "prepare-commit-msg", "commit-msg", "post-commit", "pre-auto-gc", "post-rewrite"} {
		if _, err := os.Lstat(filepath.Join(hooksDir, hook)); !os.IsNotExist(err) {
			return false
		}
	}
	if _, err := os.Lstat(filepath.Join(g.path, ".gitmodules")); !os.IsNotExist(err) {
		return false
	}
	for _, key := range []string{"user.name", "user.email"} {
		out, err := g.raw(ctx, []string{"config", "--get", key}, nil, nil, localRead)
		if err != nil || out.code != 0 || strings.TrimSpace(string(out.stdout)) == "" {
			return false
		}
	}
	return true
}

type installedCommitReply struct {
	Outcome string  `json:"outcome"`
	SHA     string  `json:"sha"`
	Code    *int    `json:"code"`
	Stderr  *string `json:"stderr"`
	Stdout  *string `json:"stdout"`
}

// RunInstalledCommit leaves the caller's repo lock held until the process is
// reaped. Once Start succeeds, even a broken transport consumes the mutation.
func (g *LocalGit) RunInstalledCommit(program string, recheck func() bool, req InstalledCommitReq) (string, bool, error) {
	if req.Sign != nil && *req.Sign {
		return "", false, nil
	}
	frame, err := json.Marshal(struct {
		Version int `json:"version"`
		Input   any `json:"input"`
	}{1, struct {
		Operation string `json:"operation"`
		Path      string `json:"path"`
		Message   string `json:"message"`
		Amend     bool   `json:"amend,omitempty"`
		Sign      *bool  `json:"sign,omitempty"`
	}{"commit", g.path, req.Message, req.Amend, req.Sign}})
	if err != nil || len(frame) > 64<<10 {
		return "", false, nil
	}
	var lastLockError error
	for attempt := 1; attempt <= 3; attempt++ {
		ctx, cancel := context.WithTimeout(g.lifecycle, g.options.LocalTimeout)
		reply, dispatched := runCommitAttempt(ctx, program, recheck, frame)
		cancel()
		if !dispatched {
			return "", lastLockError != nil, lastLockError
		}
		switch reply.Outcome {
		case "applied":
			if isLowerHexSHA40(reply.SHA) {
				return reply.SHA, true, nil
			}
			return "", true, core.Error{Kind: core.Upstream, Detail: "Git may have completed the operation. Refresh repository status before retrying."}
		case "exited":
			err := classifyError(*reply.Stderr, *reply.Stdout, *reply.Code)
			if attempt == 3 || !stageIndexLockRefusal(*reply.Stderr, g.path) {
				return "", true, err
			}
			lastLockError = err
			timer := time.NewTimer(time.Duration(attempt) * 300 * time.Millisecond)
			select {
			case <-timer.C:
			case <-g.lifecycle.Done():
				timer.Stop()
				return "", true, lastLockError
			}
		default:
			return "", true, core.Error{Kind: core.Upstream, Detail: "Git may have completed the operation. Refresh repository status before retrying."}
		}
	}
	panic("unreachable index retry")
}

func runCommitAttempt(ctx context.Context, program string, recheck func() bool, frame []byte) (installedCommitReply, bool) {
	cmd := exec.Command(program, "--mutations")
	output := configureInstalledGitCommand(cmd, frame)
	if output == nil || ctx.Err() != nil || !recheck() {
		return installedCommitReply{}, false
	}
	cmd.WaitDelay = 2 * time.Second
	control := newGitStopControl(ctx)
	defer control.cancel()
	dispatched := false
	err := runGitOwned(cmd, control, func() bool { return control.force.Load() }, func() {}, func() {
		dispatched = true
	})
	if err != nil || ctx.Err() != nil {
		return installedCommitReply{}, dispatched
	}
	var envelope struct {
		Version int                  `json:"version"`
		Output  installedCommitReply `json:"output"`
		Error   string               `json:"error"`
	}
	if json.Unmarshal(output.frame(), &envelope) != nil || envelope.Version != 1 || envelope.Error != "" {
		return installedCommitReply{}, true
	}
	reply := envelope.Output
	if reply.Outcome == "exited" && (reply.Code == nil || *reply.Code <= 0 ||
		reply.Stderr == nil || reply.Stdout == nil) {
		return installedCommitReply{}, true
	}
	return reply, true
}
