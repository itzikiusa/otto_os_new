//go:build darwin && !production

package secrets

import "testing"

func TestFromEnvDarwinDevPlaintextMatchesSource(t *testing.T) {
	t.Setenv("OTTO_SECRETS", "file")
	t.Setenv("OTTO_SECRETS_ALLOW_PLAINTEXT", "")
	_, control := FromEnv(t.TempDir())
	if control.Mode() != Plaintext {
		t.Fatal("source debug macOS build allows explicit dev file mode", control.Mode())
	}
}
