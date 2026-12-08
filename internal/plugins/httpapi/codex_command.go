package httpapi

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"otto/internal/sourceexec"
)

// Snapshot before selecting CODEX_BIN and resolving PATH. The normal host passes
// its boot environment; a directly constructed runner retains OS-default behavior.
func (r HeadlessAgents) codexEnvironment() ([]string, string) {
	environment := r.Env
	if environment == nil {
		environment = os.Environ()
	}
	environment = append([]string{}, environment...)
	binary := r.CodexBinary
	if binary == "" {
		for _, entry := range environment {
			if key, value, found := strings.Cut(entry, "="); found && key == "CODEX_BIN" {
				binary = value
			}
		}
		if strings.TrimSpace(binary) == "" {
			binary = "codex"
		}
	}
	return environment, binary
}

// Command preparation only: never starts a CLI. Source Command resolves bare
// programs against the child's PATH/cwd, before preserving the original argv[0].
func prepareCodexCommand(ctx context.Context, binary string, args []string, cwd string, environment []string) (*exec.Cmd, error) {
	// Rust current_dir("") attempts chdir("") and fails. exec.Cmd.Dir=""
	// instead inherits the daemon directory, which must not silently run a prompt.
	if cwd == "" {
		return nil, syscall.ENOENT
	}
	program, err := sourceexec.ResolveProgram(binary, cwd, environment)
	if err != nil {
		return nil, err
	}
	// Keep the raw cwd spelling: cleaning a symlink/.. changes source semantics.
	if !strings.ContainsRune(binary, os.PathSeparator) && !filepath.IsAbs(program) {
		hostCwd, err := os.Getwd()
		if err != nil {
			return nil, err
		}
		program = hostCwd + string(os.PathSeparator) + program
	}
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Args[0] = binary
	cmd.Dir = cwd
	cmd.Env = append([]string{}, environment...)
	cmd.WaitDelay = time.Second
	return cmd, nil
}
