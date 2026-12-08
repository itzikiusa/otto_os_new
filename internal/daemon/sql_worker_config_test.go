package daemon

import (
	"os"
	"path/filepath"
	"testing"

	"otto/internal/config"
)

func TestSQLWorkerSelectionAndValidationPrecedeProfileMutation(t *testing.T) {
	profile := filepath.Join(t.TempDir(), "not-created")
	configured := filepath.Join(t.TempDir(), "configured-worker")
	explicit := filepath.Join(t.TempDir(), "explicit-worker")
	cfg := config.Config{DataDir: profile, Host: "127.0.0.1", SQLWorkerPath: configured}
	server, err := NewWithOptions(cfg, BootOptions{})
	if err != nil || server.options.SQLWorkerPath != configured {
		t.Fatalf("configured worker not retained: server=%+v err=%v", server, err)
	}
	server, err = NewWithOptions(cfg, BootOptions{SQLWorkerPath: explicit})
	if err != nil || server.options.SQLWorkerPath != explicit {
		t.Fatalf("explicit worker must take precedence: server=%+v err=%v", server, err)
	}
	if _, err := NewWithOptions(cfg, BootOptions{SQLWorkerPath: "relative-worker"}); err == nil {
		t.Fatal("relative worker accepted before startup")
	}
	if _, err := os.Stat(profile); !os.IsNotExist(err) {
		t.Fatalf("configuration selection touched profile: %v", err)
	}
}
