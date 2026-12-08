package daemon

import (
	"fmt"
	"log/slog"
	"otto/internal/pty"
	"path/filepath"
)

// SessionHolderFactory is trusted boot composition, never request or persisted input.
// Generic embedders have no implicit helper-dispatch capability; nil is in-process.
type SessionHolderFactory func(string) (*pty.HolderConfig, error)

// SessionHoldersForExecutable binds the exact executable selected by a trusted
// entrypoint that implements the early pty-holder dispatch. It neither discovers
// an executable nor launches a process. Passing a Wails or Go test binary here
// without that protocol is invalid; no filename convention grants capability.
func SessionHoldersForExecutable(executable string) SessionHolderFactory {
	return func(dataDir string) (*pty.HolderConfig, error) {
		if !filepath.IsAbs(executable) {
			return nil, fmt.Errorf("holder helper requires the trusted absolute ottod executable")
		}
		return pty.HolderConfigForDataDir(dataDir, pty.HolderLauncher{Program: executable, Args: []string{"pty-holder"}}), nil
	}
}

func sessionHolderConfig(dataDir string, options BootOptions) (*pty.HolderConfig, error) {
	if options.SessionHolders == nil {
		return nil, nil
	}
	config, err := options.SessionHolders(dataDir)
	if err != nil {
		return nil, err
	}
	if config == nil {
		logger := options.Logger
		if logger == nil {
			logger = slog.Default()
		}
		logger.Warn("session persistence off: no pty-holder socket directory fits the unix socket path limit", "data_dir", dataDir)
	}
	return config, nil
}
