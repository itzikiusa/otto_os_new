package gitservice

import (
	"context"
	"encoding/json"
	"os/exec"
	"time"
)

type InstalledBlameRead func(context.Context, string, string, string) (BlameResponse, bool)

// RunInstalledBlame starts only the exact host-verified binary selected by
// the caller. The worker owns the read; the host owns its process group.
func RunInstalledBlame(ctx context.Context, program string, recheck func() bool, repo, file, rev string) (BlameResponse, bool) {
	var input struct {
		Operation string `json:"operation"`
		Path      string `json:"path"`
		File      string `json:"file"`
		Rev       string `json:"rev,omitempty"`
	}
	input.Operation = "blame"
	input.Path = repo
	input.File = file
	input.Rev = rev
	frame, err := json.Marshal(struct {
		Version int `json:"version"`
		Input   any `json:"input"`
	}{1, input})
	if err != nil || len(frame) > 64<<10 {
		return BlameResponse{}, false
	}
	cmd := exec.CommandContext(ctx, program)
	output := configureInstalledGitCommand(cmd, frame)
	if output == nil {
		return BlameResponse{}, false
	}
	configureProcessGroup(cmd)
	cmd.Cancel = func() error { return killProcessGroup(cmd) }
	cmd.WaitDelay = 100 * time.Millisecond
	if ctx.Err() != nil || recheck == nil || !recheck() || ctx.Err() != nil || cmd.Run() != nil {
		return BlameResponse{}, false
	}
	wire := output.frame()
	var reply struct {
		Version int           `json:"version"`
		Output  BlameResponse `json:"output"`
		Error   string        `json:"error"`
	}
	if wire == nil || json.Unmarshal(wire, &reply) != nil || reply.Version != 1 || reply.Error != "" || reply.Output.Lines == nil {
		return BlameResponse{}, false
	}
	return reply.Output, true
}
