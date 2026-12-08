package gitread

import (
	"context"
	"encoding/json"
	"os/exec"
	"time"

	"otto/internal/gitcmd"
)

type FileChange struct {
	Path     string  `json:"path"`
	OrigPath *string `json:"orig_path"`
	Kind     string  `json:"kind"`
	Staged   bool    `json:"staged"`
	Unstaged bool    `json:"unstaged"`
}
type RepoStatus struct {
	Branch             string       `json:"branch"`
	Upstream           *string      `json:"upstream"`
	Ahead              uint32       `json:"ahead"`
	Behind             uint32       `json:"behind"`
	Changes            []FileChange `json:"changes"`
	OpInProgress       *string      `json:"op_in_progress,omitempty"`
	UntrackedTotal     *uint32      `json:"untracked_total,omitempty"`
	UntrackedTruncated bool         `json:"untracked_truncated,omitempty"`
}

// RunStatus starts only the exact host-verified binary selected by
// the caller. The worker owns the read; the host owns its process group.
func RunStatus(ctx context.Context, program string, recheck func() bool, repo string) (RepoStatus, bool) {
	frame, err := json.Marshal(struct {
		Version int `json:"version"`
		Input   any `json:"input"`
	}{1, struct {
		Operation string `json:"operation"`
		Path      string `json:"path"`
	}{"status", repo}})
	if err != nil || len(frame) > 64<<10 {
		return RepoStatus{}, false
	}
	cmd := exec.CommandContext(ctx, program)
	output := ConfigureInstalledGitCommand(cmd, frame)
	if output == nil {
		return RepoStatus{}, false
	}
	gitcmd.ConfigureCancellation(cmd)
	cmd.WaitDelay = 100 * time.Millisecond
	if ctx.Err() != nil || recheck == nil || !recheck() || ctx.Err() != nil || cmd.Run() != nil {
		return RepoStatus{}, false
	}
	wire := output.Frame()
	var reply struct {
		Version int        `json:"version"`
		Output  RepoStatus `json:"output"`
		Error   string     `json:"error"`
	}
	if wire == nil || json.Unmarshal(wire, &reply) != nil || reply.Version != 1 || reply.Error != "" || reply.Output.Changes == nil {
		return RepoStatus{}, false
	}
	return reply.Output, true
}
