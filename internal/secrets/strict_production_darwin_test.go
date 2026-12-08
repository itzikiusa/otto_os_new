//go:build darwin && production

package secrets

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFromEnvDarwinReleasePlaintextGuard(t *testing.T) {
	t.Setenv("OTTO_SECRETS", "file")
	t.Setenv("OTTO_SECRETS_ALLOW_PLAINTEXT", "")
	_, control := FromEnv(t.TempDir())
	if control.Mode() != Encrypted {
		t.Fatal("production macOS plaintext default weakened")
	}
	t.Setenv("OTTO_SECRETS_ALLOW_PLAINTEXT", "1")
	_, control = FromEnv(t.TempDir())
	if control.Mode() != Plaintext {
		t.Fatal("explicit production opt-in refused")
	}
	t.Setenv("OTTO_SECRETS_ALLOW_PLAINTEXT", "")
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, PlaintextFile), []byte(`{}`), 0600)
	_, control = FromEnv(dir)
	if control.Mode() != Plaintext {
		t.Fatal("legacy production credential file stranded")
	}
}
