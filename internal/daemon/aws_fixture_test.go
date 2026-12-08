package daemon

import (
	"os"
	"path/filepath"
	"testing"

	"otto/internal/state"
)

func integratedAWS(t *testing.T) *bootFixture {
	t.Helper()
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".aws"), 0700); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(home, ".aws", "config")
	credentials := filepath.Join(home, ".aws", "credentials")
	if err := os.WriteFile(config, []byte("[profile isolated-fixture]\nregion = eu-west-1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(credentials, nil, 0600); err != nil {
		t.Fatal(err)
	}
	// The real production resolver sees an explicitly absent fixture binary.
	// Profile CRUD may attempt best-effort STS resolution, but cannot launch a
	// CLI, inspect an original profile, or contact a cloud endpoint in this gate.
	t.Setenv("OTTO_AWS_BIN", filepath.Join(home, "absent-aws"))
	t.Setenv("OTTO_AWS_NATIVE", "off")
	t.Setenv("AWS_CONFIG_FILE", config)
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", credentials)
	return integrated(t, func(_ *state.Store, o *BootOptions) { o.Home = func() (string, bool) { return home, true } })
}
