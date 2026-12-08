// Package gitcmd supplies the hardened git command primitive shared by daemon
// packages that do not need the higher-level LocalGit service.
package gitcmd

import (
	"context"
	"os"
	"os/exec"
	"strings"
)

// HardenedGitConfig prevents repository configuration from selecting fsmonitor
// programs or hooks during background git operations. Keep this in the
// environment rather than argv: callers inspect argv to identify the git verb,
// and credential setup may independently use GIT_CONFIG_COUNT.
const HardenedGitConfig = "'core.fsmonitor=false' 'core.hooksPath=/dev/null'"

// HardenedCommand constructs a context-owned git process. Cancel the context to
// stop the process and call Wait after Start to reap it. On macOS and Linux,
// cancellation also kills children in its process group. Go has no deterministic
// drop destructor; abandoning a command does not substitute for cancellation.
//
// Set Dir, stdio, or additional environment entries on the returned command as
// needed. In particular, authorization-aware LocalGit hook policy belongs to
// that service, not this unconditional primitive.
func HardenedCommand(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", args...)
	Harden(cmd)
	ConfigureCancellation(cmd)
	return cmd
}

// HardenedStdCommand is the synchronous builder, with the same environment and
// closed stdin. It has no owning context, like Rust's hardened_std_command.
func HardenedStdCommand(args ...string) *exec.Cmd {
	cmd := exec.Command("git", args...)
	Harden(cmd)
	return cmd
}

// Harden applies the source primitive's environment and closed stdin to an
// existing command. It preserves executable, args, working directory, other
// environment entries, and any existing cancellation policy. Production keeps
// the user's global and system git configuration.
func Harden(cmd *exec.Cmd) {
	setEnv(cmd, "GIT_TERMINAL_PROMPT", "0")
	setEnv(cmd, "GIT_CONFIG_PARAMETERS", HardenedGitConfig)
	setEnv(cmd, "GIT_PAGER", "cat")
	// os/exec connects nil Stdin to the null device rather than inheriting stdin.
	cmd.Stdin = nil
}

// TestHermetic opts throwaway fixtures out of user and system git config. It
// must be called by tests explicitly; production commands retain user config.
func TestHermetic(cmd *exec.Cmd) {
	setEnv(cmd, "GIT_CONFIG_GLOBAL", os.DevNull)
	setEnv(cmd, "GIT_CONFIG_NOSYSTEM", "1")
}

func setEnv(cmd *exec.Cmd, key, value string) {
	if cmd.Env == nil {
		cmd.Env = os.Environ()
	}
	prefix := key + "="
	env := make([]string, 0, len(cmd.Env)+1)
	for _, entry := range cmd.Env {
		if !strings.HasPrefix(entry, prefix) {
			env = append(env, entry)
		}
	}
	cmd.Env = append(env, prefix+value)
}
