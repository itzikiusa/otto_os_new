package gitservice

import (
	"context"
	"encoding/json"
	"os/exec"
	"time"

	"otto/internal/gitread"
)

type InstalledHistoryRead func(context.Context, string, LogOptions) ([]CommitInfo, bool)

// RunInstalledHistory starts only the exact host-verified binary selected by
// the caller. The worker owns the read; the host owns its process group.
func RunInstalledHistory(ctx context.Context, program string, recheck func() bool, repo string, options LogOptions) ([]CommitInfo, bool) {
	var input struct {
		Operation string  `json:"operation"`
		Path      string  `json:"path"`
		File      *string `json:"file,omitempty"`
		Limit     uint32  `json:"limit"`
		Skip      uint32  `json:"skip"`
		All       bool    `json:"all"`
		Grep      *string `json:"grep,omitempty"`
		Author    *string `json:"author,omitempty"`
	}
	input.Operation = "log"
	if options.Follow {
		input.Operation = "file_history"
	}
	input.Path, input.File = repo, options.Path
	input.Limit, input.Skip, input.All = options.Limit, options.Skip, options.All
	input.Grep, input.Author = options.Grep, options.Author
	frame, err := json.Marshal(struct {
		Version int `json:"version"`
		Input   any `json:"input"`
	}{1, input})
	if err != nil || len(frame) > 64<<10 {
		return nil, false
	}
	cmd := exec.CommandContext(ctx, program)
	output := configureInstalledGitCommand(cmd, frame)
	if output == nil {
		return nil, false
	}
	configureProcessGroup(cmd)
	cmd.Cancel = func() error { return killProcessGroup(cmd) }
	cmd.WaitDelay = 100 * time.Millisecond
	if ctx.Err() != nil || !recheck() || ctx.Err() != nil || cmd.Run() != nil {
		return nil, false
	}
	wire := output.frame()
	var reply struct {
		Version int          `json:"version"`
		Output  []CommitInfo `json:"output"`
		Error   string       `json:"error"`
	}
	if json.Unmarshal(wire, &reply) != nil || reply.Version != 1 || reply.Error != "" ||
		reply.Output == nil || uint64(len(reply.Output)) > uint64(options.Limit) {
		return nil, false
	}
	return reply.Output, true
}

// Mutations and other stock reads retain the same framing rules as status.
type installedGitReply struct{ *gitread.InstalledGitReply }

func configureInstalledGitCommand(cmd *exec.Cmd, frame []byte) *installedGitReply {
	reply := gitread.ConfigureInstalledGitCommand(cmd, frame)
	if reply == nil {
		return nil
	}
	return &installedGitReply{reply}
}

func (out *installedGitReply) frame() []byte { return out.Frame() }
