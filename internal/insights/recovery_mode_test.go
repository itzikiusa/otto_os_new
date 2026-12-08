package insights

import (
	"os"
	"path/filepath"
	"testing"
)

// Source run_insights uses Path::exists here, whereas completion validation
// separately requires regular report files. A directory still denotes partial
// work and must select recovery/--force rather than an idempotent scheduled run.
func TestSourceRecoveryModeUsesAnyExistingArtifact(t *testing.T) {
	d := t.TempDir()
	key := "daily:20261010_20261010"
	base, stem, _ := artifactStem(d, key)
	if got := recoveryMode(d, key, Scheduled); got != Scheduled {
		t.Fatal(got)
	}
	for _, name := range []string{"completion-" + stem + ".json", "metrics-" + stem + ".json", "report-" + stem + ".html"} {
		path := filepath.Join(base, name)
		if e := os.MkdirAll(path, 0700); e != nil {
			t.Fatal(e)
		}
		if got := recoveryMode(d, key, Scheduled); got != Recovery {
			t.Fatal(name, got)
		}
		if got := recoveryMode(d, key, Manual); got != Manual {
			t.Fatal(got)
		}
		if e := os.Remove(path); e != nil {
			t.Fatal(e)
		}
	}
}
