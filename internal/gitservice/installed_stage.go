package gitservice

import (
	"bytes"
	"context"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"otto/internal/core"
)

// InstalledStage runs only after host authorization and path validation.
// A true return value consumes the write, including when the acknowledgment is lost.
type InstalledStage func(context.Context, *LocalGit, []string) (bool, error)

// AllowsInstalledStage rejects effective partial-clone, promisor, and clean/process
// filter configurations as well as any requested path carrying a Git filter attribute.
func (g *LocalGit) AllowsInstalledStage(ctx context.Context, paths []string) bool {
	if len(paths) == 0 {
		return false
	}
	out, err := g.raw(ctx, []string{"config", "--get-regexp", `^(extensions\.partialclone|remote\..*\.promisor|filter\..*\.(clean|process))$`}, nil, nil, localRead)
	if err != nil || out.code != 1 {
		return false
	}
	var stdin bytes.Buffer
	for _, p := range paths {
		if !filepath.IsLocal(p) {
			return false
		}
		stdin.WriteString(p)
		stdin.WriteByte(0)
	}
	attrOut, err := g.raw(ctx, []string{"--literal-pathspecs", "check-attr", "-z", "filter", "--stdin"}, stdin.Bytes(), nil, localRead)
	if err != nil || attrOut.code != 0 {
		return false
	}
	fields := bytes.Split(attrOut.stdout, []byte{0})
	// Trailing NUL produces a final empty slice element; expect 3 fields per path.
	if len(fields) == 0 || len(fields[len(fields)-1]) != 0 {
		return false
	}
	fields = fields[:len(fields)-1]
	if len(fields) != len(paths)*3 {
		return false
	}
	for i := 0; i < len(fields); i += 3 {
		val := string(fields[i+2])
		if val != "unspecified" && val != "unset" {
			return false
		}
	}
	return true
}

type installedStageReply struct {
	Outcome string  `json:"outcome"`
	Code    *int    `json:"code"`
	Stderr  *string `json:"stderr"`
	Stdout  *string `json:"stdout"`
}

// RunInstalledStage leaves the caller's repo lock held until the process is
// reaped. Once Start succeeds, even a broken transport consumes the mutation.
func (g *LocalGit) RunInstalledStage(program string, recheck func() bool, paths []string) (bool, error) {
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
	}{"stage", g.path, paths}})
	if err != nil || len(frame) > 64<<10 {
		return false, nil
	}
	var lastLockError error
	for attempt := 1; attempt <= 3; attempt++ {
		ctx, cancel := context.WithTimeout(g.lifecycle, g.options.LocalTimeout)
		reply, dispatched := runStageAttempt(ctx, program, recheck, frame)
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

func runStageAttempt(ctx context.Context, program string, recheck func() bool, frame []byte) (installedStageReply, bool) {
	cmd := exec.Command(program, "--mutations")
	output := configureInstalledGitCommand(cmd, frame)
	if output == nil || ctx.Err() != nil || !recheck() {
		return installedStageReply{}, false
	}
	cmd.WaitDelay = 2 * time.Second
	control := newGitStopControl(ctx)
	defer control.cancel()
	dispatched := false
	err := runGitOwned(cmd, control, func() bool { return control.force.Load() }, func() {}, func() {
		dispatched = true
	})
	if err != nil || ctx.Err() != nil {
		return installedStageReply{}, dispatched
	}
	var envelope struct {
		Version int                 `json:"version"`
		Output  installedStageReply `json:"output"`
		Error   string              `json:"error"`
	}
	if json.Unmarshal(output.frame(), &envelope) != nil || envelope.Version != 1 || envelope.Error != "" {
		return installedStageReply{}, true
	}
	reply := envelope.Output
	if reply.Outcome == "exited" && (reply.Code == nil || *reply.Code <= 0 ||
		reply.Stderr == nil || reply.Stdout == nil) {
		return installedStageReply{}, true
	}
	return reply, true
}

// Only Git's refusal to acquire this exact index lock is known to have left
// the index untouched. No transport failure or other CLI error is retried.
func stageIndexLockRefusal(stderr, repo string) bool {
	want := "fatal: Unable to create '" + filepath.Join(repo, ".git", "index.lock") + "': File exists."
	for _, line := range strings.Split(stderr, "\n") {
		if strings.TrimSpace(line) == want {
			return true
		}
	}
	return false
}
