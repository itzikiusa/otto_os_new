package gitservice

import (
	"context"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"otto/internal/core"
)

// InstalledUnstage runs only after host authorization and rename expansion.
// A true return value consumes the write, including when the acknowledgment is lost.
type InstalledUnstage func(context.Context, *LocalGit, []string) (bool, error)

// AllowsInstalledUnstage rejects any effective partial-clone configuration.
func (g *LocalGit) AllowsInstalledUnstage(ctx context.Context) bool {
	out, err := g.raw(ctx, []string{"config", "--get-regexp", `^(extensions\.partialclone|remote\..*\.promisor)$`}, nil, nil, localRead)
	return err == nil && out.code == 1
}

type installedUnstageReply struct {
	Outcome string  `json:"outcome"`
	Code    *int    `json:"code"`
	Stderr  *string `json:"stderr"`
	Stdout  *string `json:"stdout"`
}

// RunInstalledUnstage leaves the caller's repo lock held until the process is
// reaped. Once Start succeeds, even a broken transport consumes the mutation.
func (g *LocalGit) RunInstalledUnstage(program string, recheck func() bool, paths []string) (bool, error) {
	for _, path := range paths {
		if !filepath.IsLocal(path) {
			return false, nil
		}
	}
	frame, err := json.Marshal(struct {
		Version int `json:"version"`
		Input   any `json:"input"`
	}{1, struct {
		Operation string   `json:"operation"`
		Path      string   `json:"path"`
		Paths     []string `json:"paths"`
	}{"unstage", g.path, paths}})
	if err != nil || len(frame) > 64<<10 {
		return false, nil
	}
	var lastLockError error
	for attempt := 1; attempt <= 3; attempt++ {
		ctx, cancel := context.WithTimeout(g.lifecycle, g.options.LocalTimeout)
		reply, dispatched := runUnstageAttempt(ctx, program, recheck, frame)
		cancel()
		if !dispatched {
			return lastLockError != nil, lastLockError
		}
		switch reply.Outcome {
		case "applied":
			return true, nil
		case "exited":
			err := classifyError(*reply.Stderr, *reply.Stdout, *reply.Code)
			if attempt == 3 || !unstageLockRefusal(*reply.Stderr, g.path) {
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

func runUnstageAttempt(ctx context.Context, program string, recheck func() bool, frame []byte) (installedUnstageReply, bool) {
	cmd := exec.Command(program, "--mutations")
	output := configureInstalledGitCommand(cmd, frame)
	if output == nil || ctx.Err() != nil || !recheck() {
		return installedUnstageReply{}, false
	}
	cmd.WaitDelay = 2 * time.Second
	control := newGitStopControl(ctx)
	defer control.cancel()
	dispatched := false
	err := runGitOwned(cmd, control, func() bool { return control.force.Load() }, func() {}, func() {
		dispatched = true
	})
	if err != nil || ctx.Err() != nil {
		return installedUnstageReply{}, dispatched
	}
	var envelope struct {
		Version int                   `json:"version"`
		Output  installedUnstageReply `json:"output"`
		Error   string                `json:"error"`
	}
	if json.Unmarshal(output.frame(), &envelope) != nil || envelope.Version != 1 || envelope.Error != "" {
		return installedUnstageReply{}, true
	}
	reply := envelope.Output
	if reply.Outcome == "exited" && (reply.Code == nil || *reply.Code <= 0 ||
		reply.Stderr == nil || reply.Stdout == nil) {
		return installedUnstageReply{}, true
	}
	return reply, true
}

// Only Git's refusal to acquire this exact index lock is known to have left
// the index untouched. No transport failure or other CLI error is retried.
func unstageLockRefusal(stderr, repo string) bool {
	want := "fatal: Unable to create '" + filepath.Join(repo, ".git", "index.lock") + "': File exists."
	for _, line := range strings.Split(stderr, "\n") {
		if strings.TrimSpace(line) == want {
			return true
		}
	}
	return false
}
