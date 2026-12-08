// Package config loads daemon configuration without touching the filesystem.
package config

import (
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
)

// DefaultPort is deliberately isolated from the installed Rust daemon's 7700.
// Switching release defaults requires the migration gate in daemon-foundation.md.
const DefaultPort uint16 = 17700

// DefaultTransferSpoolBytes bounds artifacts for the additive transfer API.
// The original database import/export routes do not use this spool budget.
const DefaultTransferSpoolBytes int64 = 512 * 1024 * 1024

type Config struct {
	DataDir string
	LogDir  string
	Port    uint16
	// Host is an IP literal. Non-loopback listeners are not implemented yet.
	Host string
	// SQLWorkerPath optionally selects the standalone SQL syntax worker.
	// An empty value uses the executable bundled beside the daemon.
	SQLWorkerPath      string
	TransferSpoolBytes int64
}

// Load preserves the source environment precedence, including explicitly empty
// values. Development default directory names differ to protect real profiles.
func Load() Config {
	home, err := os.UserHomeDir()
	if err != nil {
		// dirs::home_dir falls back to the account database when HOME is
		// absent or empty. Keep that behavior before the final '.' fallback.
		if account, lookupErr := user.Current(); lookupErr == nil && account.HomeDir != "" {
			home, err = account.HomeDir, nil
		}
	}
	if err != nil {
		home = "."
	}
	return loadConfig(home, err == nil, os.LookupEnv, func(base, part string) string { return filepath.Join(base, part) })
}

// LoadCaptured uses one trusted HOME/environment snapshot without rereading the
// process environment. Raw joins preserve OS symlink/.. resolution for installed
// paths, while Load retains its existing general configuration path contract.
// An empty home models unavailable home; nil lookup models an empty environment.
func LoadCaptured(home string, lookup func(string) (string, bool)) Config {
	hasHome := home != ""
	if !hasHome {
		home = "."
	}
	if lookup == nil {
		lookup = func(string) (string, bool) { return "", false }
	}
	return loadConfig(home, hasHome, lookup, func(base, part string) string {
		if base == "" || strings.HasSuffix(base, "/") {
			return base + part
		}
		return base + "/" + part
	})
}

func loadConfig(home string, hasHome bool, lookup func(string) (string, bool), join func(string, string) string) Config {
	data, explicitData := lookup("OTTO_DATA_DIR")
	if !explicitData {
		data = join(home, "Library/Application Support/Otto Rewrite")
	}
	logs, explicitLogs := lookup("OTTO_LOG_DIR")
	if !explicitLogs {
		if explicitData || !hasHome {
			logs = join(data, "logs")
		} else {
			logs = join(home, "Library/Logs/Otto Rewrite")
		}
	}
	port := DefaultPort
	if raw, ok := lookup("OTTO_PORT"); ok {
		// Rust's u16 parser permits one leading plus but no whitespace/sign -.
		raw = strings.TrimPrefix(raw, "+")
		if parsed, err := strconv.ParseUint(raw, 10, 16); err == nil {
			port = uint16(parsed)
		}
	}
	spoolBytes := DefaultTransferSpoolBytes
	if raw, present := lookup("OTTO_TRANSFER_SPOOL_BYTES"); present {
		value, parseErr := strconv.ParseInt(raw, 10, 64)
		if parseErr != nil || value <= 0 {
			// Preserve invalid configuration for startup validation, before any
			// profile is opened, instead of silently ignoring the operator's cap.
			spoolBytes = -1
		} else {
			spoolBytes = value
		}
	}
	worker, _ := lookup("OTTO_SQL_AST_BIN")
	return Config{DataDir: data, LogDir: logs, Port: port, Host: "127.0.0.1", SQLWorkerPath: worker, TransferSpoolBytes: spoolBytes}
}

func (c Config) DBPath() string { return filepath.Join(c.DataDir, "otto.db") }
