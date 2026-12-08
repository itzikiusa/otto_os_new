package supervisor

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestPluginCloneRepeatedSuffixUsesSourceInstallDestinationWithoutLaunch(t *testing.T) {
	m, _, _ := newFixture(t, healthy)
	called := false
	m.deps.Clone = func(_ context.Context, source, dest string) error {
		called = true
		if source != "https://example.invalid/package.git.git///" || dest != filepath.Join(m.cfg.PluginsHome, "package") {
			t.Fatal("source clone URL/destination mismatch", source, dest)
		}
		if err := os.MkdirAll(dest, 0700); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dest, "otto-plugin.json"), []byte(`{"slug":"suffix-fixture","name":"Fixture","exec":["never-executed"]}`), 0600)
	}
	installed, err := m.Install(context.Background(), "https://example.invalid/package.git.git///")
	if err != nil || !called || installed.Source != filepath.Join(m.cfg.PluginsHome, "package") || installed.Enabled {
		t.Fatal("source repeated-suffix installation lost", installed.Source, called, err)
	}
}
func TestPluginCloneOnlyRepeatedSuffixIsRejectedBeforeCloneWithoutLaunch(t *testing.T) {
	m, _, _ := newFixture(t, healthy)
	m.deps.Clone = func(context.Context, string, string) error {
		t.Fatal("empty source component reached clone")
		return nil
	}
	if _, err := m.Install(context.Background(), "https://example.invalid/.git.git"); err == nil {
		t.Fatal("source empty repeated-suffix directory accepted")
	}
}
