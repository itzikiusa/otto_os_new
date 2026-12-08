package gitservice

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"otto/internal/core"
)

// InstalledHunkReq describes a host-validated, host-assembled hunk patch
// eligible for the verified installed Git RC6 worker (--mutations).
type InstalledHunkReq struct {
	Operation string
	Path      string
	Patch     []byte
}

// InstalledHunk runs only after host authorization, diff fingerprint check,
// discard confirmation, patch construction, and discard StashBackup custody.
// A true return value consumes the write, including when the acknowledgment is lost.
type InstalledHunk func(context.Context, *LocalGit, InstalledHunkReq) (bool, error)

func (g *LocalGit) canUseInstalledHunk() bool {
	return g.options.InstalledHunk != nil && g.options.GitBinary == "git" &&
		len(g.options.Environment) == 0 && g.options.LocalTimeout == 30*time.Second && g.options.StdoutLimit == StdoutCeiling
}

// AllowsInstalledHunk requires a pre-existing HEAD and rejects effective
// partial-clone, promisor, clean/smudge/process filter, submodule, and
// per-path Git filter attribute configurations.
func (g *LocalGit) AllowsInstalledHunk(ctx context.Context, path string) bool {
	if !filepath.IsLocal(path) || !g.verify(ctx, "HEAD") {
		return false
	}
	cfgOut, err := g.raw(ctx, []string{"config", "--get-regexp", `^(extensions\.partialclone|remote\..*\.promisor|filter\..*\.(clean|smudge|process)|submodule\.recurse)$`}, nil, nil, localRead)
	if err != nil || cfgOut.code != 1 {
		return false
	}
	if _, err := os.Lstat(filepath.Join(g.path, ".gitmodules")); !os.IsNotExist(err) {
		return false
	}
	var stdin bytes.Buffer
	stdin.WriteString(path)
	stdin.WriteByte(0)
	attrOut, err := g.raw(ctx, []string{"--literal-pathspecs", "check-attr", "-z", "filter", "--stdin"}, stdin.Bytes(), nil, localRead)
	if err != nil || attrOut.code != 0 {
		return false
	}
	fields := bytes.Split(attrOut.stdout, []byte{0})
	if len(fields) != 4 || len(fields[3]) != 0 {
		return false
	}
	val := string(fields[2])
	return val == "unspecified" || val == "unset"
}

type installedHunkReply struct {
	Outcome string  `json:"outcome"`
	Code    *int    `json:"code"`
	Stderr  *string `json:"stderr"`
	Stdout  *string `json:"stdout"`
}

// RunInstalledHunk leaves the caller's repo lock held until the process is
// reaped. Once Start succeeds, even a broken transport consumes the mutation.
func (g *LocalGit) RunInstalledHunk(program string, recheck func() bool, req InstalledHunkReq) (bool, error) {
	switch req.Operation {
	case "stage_hunk", "unstage_hunk", "discard_hunk":
	default:
		return false, nil
	}
	if len(req.Patch) == 0 || len(req.Patch) > 30<<10 {
		return false, nil
	}
	frame, err := json.Marshal(struct {
		Version int `json:"version"`
		Input   any `json:"input"`
	}{1, struct {
		Operation string `json:"operation"`
		Path      string `json:"path"`
		PatchHex  string `json:"patch_hex"`
	}{req.Operation, g.path, hex.EncodeToString(req.Patch)}})
	if err != nil || len(frame) > 64<<10 {
		return false, nil
	}
	var lastLockError error
	for attempt := 1; attempt <= 3; attempt++ {
		ctx, cancel := context.WithTimeout(g.lifecycle, g.options.LocalTimeout)
		reply, dispatched := runHunkAttempt(ctx, program, recheck, frame)
		cancel()
		if !dispatched {
			return lastLockError != nil, lastLockError
		}
		switch reply.Outcome {
		case "applied":
			return true, nil
		case "exited":
			err := classifyApplyPatchError(*reply.Stderr, *reply.Stdout, *reply.Code)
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

func runHunkAttempt(ctx context.Context, program string, recheck func() bool, frame []byte) (installedHunkReply, bool) {
	cmd := exec.Command(program, "--mutations")
	output := configureInstalledGitCommand(cmd, frame)
	if output == nil || ctx.Err() != nil || !recheck() {
		return installedHunkReply{}, false
	}
	cmd.WaitDelay = 2 * time.Second
	control := newGitStopControl(ctx)
	defer control.cancel()
	dispatched := false
	err := runGitOwned(cmd, control, func() bool { return control.force.Load() }, func() {}, func() {
		dispatched = true
	})
	if err != nil || ctx.Err() != nil {
		return installedHunkReply{}, dispatched
	}
	var envelope struct {
		Version int                `json:"version"`
		Output  installedHunkReply `json:"output"`
		Error   string             `json:"error"`
	}
	if json.Unmarshal(output.frame(), &envelope) != nil || envelope.Version != 1 || envelope.Error != "" {
		return installedHunkReply{}, true
	}
	reply := envelope.Output
	if reply.Outcome == "exited" && (reply.Code == nil || *reply.Code <= 0 ||
		reply.Stderr == nil || reply.Stdout == nil) {
		return installedHunkReply{}, true
	}
	return reply, true
}
