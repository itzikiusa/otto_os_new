package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCapturedConfigKeepsRawHomeAndExplicitEmptyEnvironment(t *testing.T) {
	root := t.TempDir()
	deep := filepath.Join(root, "resolved", "deep")
	if err := os.MkdirAll(deep, 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "alias")
	if err := os.Symlink(deep, alias); err != nil {
		t.Fatal(err)
	}
	home := alias + "/.."
	absent := func(string) (string, bool) { return "", false }
	cfg := LoadCaptured(home, absent)
	if cfg.DataDir != home+"/Library/Application Support/Otto Rewrite" || cfg.LogDir != home+"/Library/Logs/Otto Rewrite" || cfg.Port != 17700 || cfg.Host != "127.0.0.1" {
		t.Fatal("captured rewrite defaults cleaned or changed", cfg)
	}
	if err := os.MkdirAll(cfg.DataDir, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "resolved", "Library/Application Support/Otto Rewrite")); err != nil {
		t.Fatal("OS alias resolution lost", err)
	}
	if _, err := os.Stat(filepath.Join(root, "Library")); !os.IsNotExist(err) {
		t.Fatal("lexical HOME selected", err)
	}
	for _, values := range []map[string]string{{"OTTO_DATA_DIR": ""}, {"OTTO_DATA_DIR": "", "OTTO_LOG_DIR": ""}, {"OTTO_DATA_DIR": alias + "/../profile"}, {"OTTO_LOG_DIR": alias + "/../logs"}} {
		lookup := func(key string) (string, bool) { v, ok := values[key]; return v, ok }
		got := LoadCaptured(home, lookup)
		if value, ok := values["OTTO_DATA_DIR"]; ok && got.DataDir != value {
			t.Fatal("explicit data changed", got)
		}
		wantLogs := home + "/Library/Logs/Otto Rewrite"
		if value, ok := values["OTTO_DATA_DIR"]; ok {
			if value == "" {
				wantLogs = "logs"
			} else {
				wantLogs = value + "/logs"
			}
		}
		if value, ok := values["OTTO_LOG_DIR"]; ok {
			wantLogs = value
		}
		if got.LogDir != wantLogs {
			t.Fatal("source precedence changed", got.LogDir, wantLogs)
		}
	}
}
func TestCapturedConfigReusesPortSpoolAndWorkerParser(t *testing.T) {
	values := map[string]string{"OTTO_PORT": "+17701", "OTTO_TRANSFER_SPOOL_BYTES": "6442450944", "OTTO_SQL_AST_BIN": "/captured/../worker"}
	calls := map[string]int{}
	cfg := LoadCaptured("/captured/../home", func(key string) (string, bool) { calls[key]++; v, ok := values[key]; return v, ok })
	if cfg.Port != 17701 || cfg.TransferSpoolBytes != 6442450944 || cfg.SQLWorkerPath != values["OTTO_SQL_AST_BIN"] {
		t.Fatal("captured parser drift", cfg)
	}
	for key, count := range calls {
		if count != 1 || key == "HOME" {
			t.Fatal("ambient or repeated lookup", key, count)
		}
	}
	values["OTTO_PORT"] = " 17701"
	values["OTTO_TRANSFER_SPOOL_BYTES"] = "0"
	cfg = LoadCaptured("/home", func(key string) (string, bool) { v, ok := values[key]; return v, ok })
	if cfg.Port != DefaultPort || cfg.TransferSpoolBytes != -1 {
		t.Fatal("invalid config silently normalized", cfg)
	}
}
