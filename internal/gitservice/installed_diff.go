package gitservice

import (
	"context"
	"encoding/json"
	"os/exec"
	"time"
)

type InstalledDiffRead func(context.Context, string, DiffTarget, DiffOptions) (DiffResponse, bool)

func allowsInstalledDiff(target DiffTarget, options DiffOptions) bool {
	if options.Summary {
		if options.Caps != nil {
			return false
		}
		switch target.Kind {
		case "worktree", "staged", "commit", "range", "merge_base":
			return true
		default:
			return false
		}
	}
	if target.Kind != "worktree" && target.Kind != "staged" {
		return false
	}
	if options.Caps == nil {
		return false
	}
	if *options.Caps == DefaultDiffCaps {
		return true
	}
	return *options.Caps == FullFileDiffCaps && options.Path != nil
}

func formatInstalledDiffTarget(target DiffTarget) (string, bool) {
	switch target.Kind {
	case "worktree", "working", "staged":
		return target.Kind, true
	case "commit":
		if target.A == "" {
			return "", false
		}
		return "commit:" + target.A, true
	case "range":
		if target.A == "" || target.B == "" {
			return "", false
		}
		return "range:" + target.A + ".." + target.B, true
	case "merge_base":
		if target.A == "" || target.B == "" {
			return "", false
		}
		return "range:" + target.A + "..." + target.B, true
	default:
		return "", false
	}
}

// RunInstalledDiff starts only the exact host-verified binary selected by
// the caller. The worker owns the read; the host owns its process group.
func RunInstalledDiff(ctx context.Context, program string, recheck func() bool, repo string, target DiffTarget, options DiffOptions) (DiffResponse, bool) {
	targetStr, ok := formatInstalledDiffTarget(target)
	if !ok {
		return DiffResponse{}, false
	}
	var input struct {
		Operation string `json:"operation"`
		Path      string `json:"path"`
		Target    string `json:"target"`
		File      string `json:"file,omitempty"`
		OldPath   string `json:"old_path,omitempty"`
		Summary   bool   `json:"summary,omitempty"`
		Full      bool   `json:"full,omitempty"`
	}
	input.Operation = "diff"
	input.Path = repo
	input.Target = targetStr
	if options.Path != nil {
		input.File = *options.Path
	}
	if options.OldPath != nil {
		input.OldPath = *options.OldPath
	}
	input.Summary = options.Summary
	if !options.Summary && options.Caps != nil && *options.Caps == FullFileDiffCaps {
		input.Full = true
	}
	frame, err := json.Marshal(struct {
		Version int `json:"version"`
		Input   any `json:"input"`
	}{1, input})
	if err != nil || len(frame) > 64<<10 {
		return DiffResponse{}, false
	}
	cmd := exec.CommandContext(ctx, program)
	output := configureInstalledGitCommand(cmd, frame)
	if output == nil {
		return DiffResponse{}, false
	}
	configureProcessGroup(cmd)
	cmd.Cancel = func() error { return killProcessGroup(cmd) }
	cmd.WaitDelay = 100 * time.Millisecond
	if ctx.Err() != nil || recheck == nil || !recheck() || ctx.Err() != nil || cmd.Run() != nil {
		return DiffResponse{}, false
	}
	wire := output.frame()
	var reply struct {
		Version int          `json:"version"`
		Output  DiffResponse `json:"output"`
		Error   string       `json:"error"`
	}
	if wire == nil || json.Unmarshal(wire, &reply) != nil || reply.Version != 1 || reply.Error != "" || reply.Output.Files == nil {
		return DiffResponse{}, false
	}
	return reply.Output, true
}
