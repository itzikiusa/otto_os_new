package gitservice

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"otto/internal/core"
)

// InstalledStashReq describes a stash save or membership-checked apply
// eligible for the verified installed Git RC6 worker (--mutations).
type InstalledStashReq struct {
	Operation string
	SHA       string
}

// InstalledStash runs only after host authorization (and stash membership
// verification for apply). A true return value consumes the write, including
// when the acknowledgment is lost.
type InstalledStash func(context.Context, *LocalGit, InstalledStashReq) (bool, error)

func (g *LocalGit) canUseInstalledStash() bool {
	return g.options.InstalledStash != nil && g.options.GitBinary == "git" &&
		len(g.options.Environment) == 0 && g.options.LocalTimeout == 30*time.Second && g.options.StdoutLimit == StdoutCeiling
}

func isLowerHexSHA40(s string) bool {
	if len(s) != 40 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

// AllowsInstalledStash requires a pre-existing HEAD and rejects effective
// partial-clone, promisor, clean/smudge/process filter, and submodule settings.
func (g *LocalGit) AllowsInstalledStash(ctx context.Context) bool {
	if !g.verify(ctx, "HEAD") {
		return false
	}
	cfgOut, err := g.raw(ctx, []string{"config", "--get-regexp", `^(extensions\.partialclone|remote\..*\.promisor|filter\..*\.(clean|smudge|process)|submodule\.recurse)$`}, nil, nil, localRead)
	if err != nil || cfgOut.code != 1 {
		return false
	}
	if _, err := os.Lstat(filepath.Join(g.path, ".gitmodules")); !os.IsNotExist(err) {
		return false
	}
	return true
}

type installedStashReply struct {
	Outcome    string  `json:"outcome"`
	Conflicted bool    `json:"conflicted"`
	Code       *int    `json:"code"`
	Stderr     *string `json:"stderr"`
	Stdout     *string `json:"stdout"`
}

// RunInstalledStash leaves the caller's repo lock held until the process is
// reaped. Once Start succeeds, even a broken transport consumes the mutation.
func (g *LocalGit) RunInstalledStash(program string, recheck func() bool, req InstalledStashReq) (bool, error) {
	var input any
	switch req.Operation {
	case "stash_save":
		input = struct {
			Operation string `json:"operation"`
			Path      string `json:"path"`
		}{"stash_save", g.path}
	case "stash_apply":
		if !isLowerHexSHA40(req.SHA) {
			return false, nil
		}
		input = struct {
			Operation string `json:"operation"`
			Path      string `json:"path"`
			SHA       string `json:"sha"`
		}{"stash_apply", g.path, req.SHA}
	default:
		return false, nil
	}
	frame, err := json.Marshal(struct {
		Version int `json:"version"`
		Input   any `json:"input"`
	}{1, input})
	if err != nil || len(frame) > 64<<10 {
		return false, nil
	}
	var lastLockError error
	for attempt := 1; attempt <= 3; attempt++ {
		ctx, cancel := context.WithTimeout(g.lifecycle, g.options.LocalTimeout)
		reply, dispatched := runStashAttempt(ctx, program, recheck, frame)
		cancel()
		if !dispatched {
			return lastLockError != nil, lastLockError
		}
		switch reply.Outcome {
		case "applied":
			if req.Operation == "stash_save" {
				return true, nil
			}
			return true, core.Error{Kind: core.Upstream, Detail: "Git may have completed the operation. Refresh repository status before retrying."}
		case "no_changes":
			if req.Operation == "stash_save" {
				return true, invalid("nothing to stash — the working tree has no local changes")
			}
			return true, core.Error{Kind: core.Upstream, Detail: "Git may have completed the operation. Refresh repository status before retrying."}
		case "stash_applied":
			if req.Operation == "stash_apply" {
				return true, nil
			}
			return true, core.Error{Kind: core.Upstream, Detail: "Git may have completed the operation. Refresh repository status before retrying."}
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

func runStashAttempt(ctx context.Context, program string, recheck func() bool, frame []byte) (installedStashReply, bool) {
	cmd := exec.Command(program, "--mutations")
	output := configureInstalledGitCommand(cmd, frame)
	if output == nil || ctx.Err() != nil || !recheck() {
		return installedStashReply{}, false
	}
	cmd.WaitDelay = 2 * time.Second
	control := newGitStopControl(ctx)
	defer control.cancel()
	dispatched := false
	err := runGitOwned(cmd, control, func() bool { return control.force.Load() }, func() {}, func() {
		dispatched = true
	})
	if err != nil || ctx.Err() != nil {
		return installedStashReply{}, dispatched
	}
	var envelope struct {
		Version int                 `json:"version"`
		Output  installedStashReply `json:"output"`
		Error   string              `json:"error"`
	}
	if json.Unmarshal(output.frame(), &envelope) != nil || envelope.Version != 1 || envelope.Error != "" {
		return installedStashReply{}, true
	}
	reply := envelope.Output
	if reply.Outcome == "exited" && (reply.Code == nil || *reply.Code <= 0 ||
		reply.Stderr == nil || reply.Stdout == nil) {
		return installedStashReply{}, true
	}
	return reply, true
}
