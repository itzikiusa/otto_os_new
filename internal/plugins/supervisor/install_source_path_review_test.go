package supervisor

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"otto/internal/transcript"
)

func TestPluginSourceInstallHomeSymlinkParentAndRawRecord(t *testing.T) {
	m, _, _ := newFixture(t, healthy)
	base := t.TempDir()
	if err := os.MkdirAll(filepath.Join(base, "physical", "deep"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(base, "physical", "deep"), filepath.Join(base, "alias")); err != nil {
		t.Fatal(err)
	}
	m.cfg.PluginsHome = base + "/alias/../plugins"
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "otto-plugin.json"), []byte(`{"slug":"path-fixture","name":"Fixture","exec":["never-executed"]}`), 0600); err != nil {
		t.Fatal(err)
	}
	record, err := m.Install(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	expected := transcript.JoinPath(m.cfg.PluginsHome, "path-fixture")
	if record.Source != expected {
		t.Errorf("source raw record: got %q want %q", record.Source, expected)
	}
	if _, err := os.Stat(filepath.Join(base, "physical", "plugins", "path-fixture", "otto-plugin.json")); err != nil {
		t.Errorf("physical source destination missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(base, "plugins", "path-fixture")); !os.IsNotExist(err) {
		t.Errorf("lexical wrong destination used: %v", err)
	}
}

func TestPluginSourceInstallRetainsRelativeRecord(t *testing.T) {
	m, _, _ := newFixture(t, healthy)
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	m.cfg.PluginsHome, err = filepath.Rel(cwd, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "otto-plugin.json"), []byte(`{"slug":"relative-fixture","name":"Fixture","exec":["never-executed"]}`), 0600); err != nil {
		t.Fatal(err)
	}
	record, err := m.Install(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	if want := transcript.JoinPath(m.cfg.PluginsHome, "relative-fixture"); record.Source != want {
		t.Errorf("source relative record got %q want %q", record.Source, want)
	}
}
