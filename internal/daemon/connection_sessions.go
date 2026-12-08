package daemon

import (
	"os"
	"path/filepath"
	"unicode/utf8"

	"otto/internal/sshplan"
)

// Resolve current source-supported shell/SSH settings at each open. Reading
// the user's SSH config is intentionally allowed outside any workspace.
func connectionTerminal(options BootOptions) sshplan.TerminalOptions {
	terminal := sshplan.TerminalOptions{Shell: os.Getenv("SHELL")}
	home, err := os.UserHomeDir()
	ok := err == nil && home != ""
	if options.Home != nil {
		home, ok = options.Home()
	}
	if ok {
		if raw, err := os.ReadFile(filepath.Join(home, ".ssh", "config")); err == nil && utf8.Valid(raw) {
			text := string(raw)
			terminal.UserConfig = &text
		}
	}
	return terminal
}
