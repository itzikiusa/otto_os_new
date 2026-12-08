package config

import (
	"os"
	"os/user"
	"path/filepath"
	"testing"
)

func unset(t *testing.T, key string) {
	t.Helper()
	old, existed := os.LookupEnv(key)
	if err := os.Unsetenv(key); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if existed {
			_ = os.Setenv(key, old)
		} else {
			_ = os.Unsetenv(key)
		}
	})
}

func TestDevelopmentDefaultsAreIsolated(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, key := range []string{"OTTO_DATA_DIR", "OTTO_LOG_DIR", "OTTO_PORT"} {
		unset(t, key)
	}
	cfg := Load()
	if cfg.DataDir != filepath.Join(home, "Library/Application Support/Otto Rewrite") || cfg.LogDir != filepath.Join(home, "Library/Logs/Otto Rewrite") || cfg.Port != 17700 || cfg.Host != "127.0.0.1" {
		t.Fatalf("unsafe development defaults: %+v", cfg)
	}
	if cfg.DBPath() != filepath.Join(cfg.DataDir, "otto.db") {
		t.Fatal(cfg.DBPath())
	}
	if _, err := os.Stat(cfg.DataDir); !os.IsNotExist(err) {
		t.Fatalf("config loading mutated profile: %v", err)
	}
}

func TestEnvironmentPrecedenceAndPortParsing(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("OTTO_DATA_DIR", filepath.Join(t.TempDir(), "profile"))
	unset(t, "OTTO_LOG_DIR")
	if cfg := Load(); cfg.LogDir != filepath.Join(cfg.DataDir, "logs") {
		t.Fatalf("profile logs: %+v", cfg)
	}
	t.Setenv("OTTO_LOG_DIR", filepath.Join(t.TempDir(), "explicit-logs"))
	if cfg := Load(); cfg.LogDir != os.Getenv("OTTO_LOG_DIR") {
		t.Fatalf("explicit logs: %+v", cfg)
	}
	for input, want := range map[string]uint16{"0": 0, "7700": 7700, "65535": 65535, "+17701": 17701, "65536": 17700, "-1": 17700, " 7700": 17700, "": 17700, "invalid": 17700} {
		t.Run(input, func(t *testing.T) {
			t.Setenv("OTTO_PORT", input)
			if got := Load().Port; got != want {
				t.Fatalf("port(%q)=%d, want %d", input, got, want)
			}
		})
	}
}

func TestExplicitEmptyEnvironmentIsNotMissing(t *testing.T) {
	t.Setenv("OTTO_DATA_DIR", "")
	unset(t, "OTTO_LOG_DIR")
	if cfg := Load(); cfg.DataDir != "" || cfg.LogDir != "logs" || cfg.DBPath() != "otto.db" {
		t.Fatalf("empty data override: %+v", cfg)
	}
	t.Setenv("OTTO_LOG_DIR", "")
	if cfg := Load(); cfg.LogDir != "" {
		t.Fatalf("empty log override: %+v", cfg)
	}
}

func TestMissingHomeUsesAccountHomeLikeDirsCrate(t *testing.T) {
	account, err := user.Current()
	if err != nil || account.HomeDir == "" {
		t.Skip("current account has no resolvable home")
	}
	for _, key := range []string{"HOME", "OTTO_DATA_DIR", "OTTO_LOG_DIR", "OTTO_PORT"} {
		unset(t, key)
	}
	wantData := filepath.Join(account.HomeDir, "Library/Application Support/Otto Rewrite")
	wantLog := filepath.Join(account.HomeDir, "Library/Logs/Otto Rewrite")
	for _, emptyHome := range []bool{false, true} {
		if emptyHome {
			t.Setenv("HOME", "")
		}
		cfg := Load()
		if cfg.DataDir != wantData || cfg.LogDir != wantLog {
			t.Fatalf("HOME unset/empty must fall back to account: %+v", cfg)
		}
	}
}
