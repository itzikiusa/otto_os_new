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

// InstalledCheckout runs only for existing local branch checkout after host
// authorization and ref validation. A true return value consumes the write,
// including when the acknowledgment is lost.
type InstalledCheckout func(context.Context, *LocalGit, string) (bool, error)

// AllowsInstalledCheckout accepts only existing local branches on repos with a
// pre-existing HEAD and no effective promisor, custom hooksPath, post-checkout
// hook, clean/smudge/process filter, or submodule checkout configuration.
func (g *LocalGit) AllowsInstalledCheckout(ctx context.Context, branch string) bool {
	if branch == "" || branch == "HEAD" || branch == "-" || strings.HasPrefix(branch, "refs/") {
		return false
	}
	if !g.verify(ctx, "HEAD") {
		return false
	}
	refOut, err := g.raw(ctx, []string{"show-ref", "--verify", "--quiet", "refs/heads/" + branch}, nil, nil, localRead)
	if err != nil || refOut.code != 0 {
		return false
	}
	cfgOut, err := g.raw(ctx, []string{"config", "--get-regexp", `^(extensions\.partialclone|remote\..*\.promisor|filter\..*\.(clean|smudge|process)|submodule\.recurse)$`}, nil, nil, localRead)
	if err != nil || cfgOut.code != 1 {
		return false
	}
	if g.hasConfiguredHooksPath(ctx) {
		return false
	}
	if _, err := os.Lstat(filepath.Join(g.path, ".git", "hooks", "post-checkout")); !os.IsNotExist(err) {
		return false
	}
	if _, err := os.Lstat(filepath.Join(g.path, ".gitmodules")); !os.IsNotExist(err) {
		return false
	}
	return true
}

func (g *LocalGit) hasConfiguredHooksPath(ctx context.Context) bool {
	out, err := g.raw(ctx, []string{"config", "--show-scope", "--get-all", "core.hooksPath"}, nil, nil, localRead)
	if err != nil {
		return true
	}
	if out.code == 1 {
		return false
	}
	if out.code != 0 {
		return true
	}
	for _, line := range strings.Split(string(out.stdout), "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			continue
		}
		if !strings.HasPrefix(line, "command\t") {
			return true
		}
	}
	return false
}

type installedCheckoutReply struct {
	Outcome string  `json:"outcome"`
	Code    *int    `json:"code"`
	Stderr  *string `json:"stderr"`
	Stdout  *string `json:"stdout"`
}

// RunInstalledCheckout leaves the caller's repo lock held until the process is
// reaped. Once Start succeeds, even a broken transport consumes the mutation.
func (g *LocalGit) RunInstalledCheckout(program string, recheck func() bool, branch string) (bool, error) {
	frame, err := json.Marshal(struct {
		Version int `json:"version"`
		Input   any `json:"input"`
	}{1, struct {
		Operation string `json:"operation"`
		Path      string `json:"path"`
		Branch    string `json:"branch"`
	}{"checkout", g.path, branch}})
	if err != nil || len(frame) > 64<<10 {
		return false, nil
	}
	var lastLockError error
	for attempt := 1; attempt <= 3; attempt++ {
		ctx, cancel := context.WithTimeout(g.lifecycle, g.options.LocalTimeout)
		reply, dispatched := runCheckoutAttempt(ctx, program, recheck, frame)
		cancel()
		if !dispatched {
			return lastLockError != nil, lastLockError
		}
		switch reply.Outcome {
		case "applied":
			return true, nil
		case "exited":
			err := classifyError(*reply.Stderr, *reply.Stdout, *reply.Code)
			if attempt == 3 || !stageIndexLockRefusal(*reply.Stderr, g.path) {
				return true, err
			}
			lastLockError = err
			timer := time.NewTimer(time.Duration(attempt) * 300 * time.Millisecond)
			select {
			case <-timer.C:
			case <-g.lifecycle.Done():
				timer.Stop()
				return true, lastLockError
			}
		default:
			return true, core.Error{Kind: core.Upstream, Detail: "Git may have completed the operation. Refresh repository status before retrying."}
		}
	}
	panic("unreachable index retry")
}

func runCheckoutAttempt(ctx context.Context, program string, recheck func() bool, frame []byte) (installedCheckoutReply, bool) {
	cmd := exec.Command(program, "--mutations")
	output := configureInstalledGitCommand(cmd, frame)
	if output == nil || ctx.Err() != nil || !recheck() {
		return installedCheckoutReply{}, false
	}
	cmd.WaitDelay = 2 * time.Second
	control := newGitStopControl(ctx)
	defer control.cancel()
	dispatched := false
	err := runGitOwned(cmd, control, func() bool { return control.force.Load() }, func() {}, func() {
		dispatched = true
	})
	if err != nil || ctx.Err() != nil {
		return installedCheckoutReply{}, dispatched
	}
	var envelope struct {
		Version int                    `json:"version"`
		Output  installedCheckoutReply `json:"output"`
		Error   string                 `json:"error"`
	}
	if json.Unmarshal(output.frame(), &envelope) != nil || envelope.Version != 1 || envelope.Error != "" {
		return installedCheckoutReply{}, true
	}
	reply := envelope.Output
	if reply.Outcome == "exited" && (reply.Code == nil || *reply.Code <= 0 ||
		reply.Stderr == nil || reply.Stdout == nil) {
		return installedCheckoutReply{}, true
	}
	return reply, true
}
