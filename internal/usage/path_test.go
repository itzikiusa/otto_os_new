package usage

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestOwnedUsagePathsPreserveSymlinkParentTraversal(t *testing.T) {
	root := t.TempDir()
	physical := filepath.Join(root, "physical")
	if err := os.MkdirAll(filepath.Join(physical, "deep"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(physical, "selected"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "selected"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(physical, "deep"), filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	dir := root + "/link/../selected"
	cfg, err := WriteServerConfig(dir, 18123)
	if err != nil {
		t.Fatal(err)
	}
	if cfg != dir+"/server/config.xml" {
		t.Fatalf("source PathBuf::join was cleaned: %s", cfg)
	}
	if _, err = os.Stat(filepath.Join(physical, "selected/server/config.xml")); err != nil {
		t.Fatal("config wrote wrong physical tree", err)
	}
	if _, err = os.Stat(filepath.Join(root, "selected/server/config.xml")); !os.IsNotExist(err) {
		t.Fatal("lexical trap tree modified", err)
	}
	disabled := DefaultConfig()
	disabled.Enabled = false
	e := StartEngine(context.Background(), disabled, dir, EngineOptions{Locate: func(*string) (string, error) { return "", nil }})
	defer e.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err = e.IngestionCheckpoint(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(physical, "selected/usage-ingestion.sqlite3")); err != nil {
		t.Fatal("journal wrote wrong physical tree", err)
	}
	if _, err = os.Stat(filepath.Join(root, "selected/usage-ingestion.sqlite3")); !os.IsNotExist(err) {
		t.Fatal("lexical trap journal modified", err)
	}
}
