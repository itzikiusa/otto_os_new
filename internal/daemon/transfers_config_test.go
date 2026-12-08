package daemon

import (
	"os"
	"path/filepath"
	"testing"

	"otto/internal/config"
)

func TestInvalidTransferBudgetRefusedBeforeProfileMutation(t *testing.T) {
	profile := filepath.Join(t.TempDir(), "absent-profile")
	if _, err := New(config.Config{DataDir: profile, TransferSpoolBytes: -1}); err == nil {
		t.Fatal("invalid configured artifact budget accepted")
	}
	if _, err := NewWithOptions(config.Config{DataDir: profile}, BootOptions{TransferSpoolBytes: -1}); err == nil {
		t.Fatal("invalid explicit artifact budget accepted")
	}
	if _, err := os.Stat(profile); !os.IsNotExist(err) {
		t.Fatalf("invalid configuration touched profile: %v", err)
	}
}
