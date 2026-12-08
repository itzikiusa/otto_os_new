package vault

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func revisionListingScale(t *testing.T, n int) {
	t.Helper()
	eng, root := engineFixture(t)
	ctx := context.Background()
	v, err := eng.Register(ctx, "w", "Indexed history scale", &root, false)
	if err != nil {
		t.Fatal(err)
	}
	history := filepath.Join(root, ".otto-history")
	if err = os.MkdirAll(history, 0700); err != nil {
		t.Fatal(err)
	}
	stride := n / 50
	put := func(i int, path string) {
		t.Helper()
		id := fmt.Sprintf("r%08d", i)
		dir := filepath.Join(history, id)
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(VaultRevision{ID: id, Path: path, CreatedAt: "2026-01-01T00:00:00Z", AfterHash: "x", Reason: "note write", Committed: true})
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(dir, "meta.json"), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < n; i++ {
		path := "other.md"
		if i%stride == 0 {
			path = "a.md"
		}
		put(i, path)
	}
	path := "a.md"
	first, err := eng.Revisions(ctx, "w", v.ID, &path)
	if err != nil || len(first) != n/stride || first[0].ID != fmt.Sprintf("r%08d", n-stride) {
		t.Fatal(len(first), err)
	}
	if _, err = os.Stat(filepath.Join(history, ".path-index.jsonl")); err != nil {
		t.Fatal(err)
	}
	reads := recoveryIndexMetaReads.Load()
	started := time.Now()
	warm, err := eng.Revisions(ctx, "w", v.ID, &path)
	elapsed := time.Since(started)
	if err != nil || len(warm) != n/stride || recoveryIndexMetaReads.Load() != reads {
		t.Fatal("warm listing reread all metadata", len(warm), err, recoveryIndexMetaReads.Load()-reads)
	}
	// Preserve the source debug-test headroom; release50ms remains a separate
	// optimized-build measurement, never inferred from a race-instrumented run.
	if elapsed >= 250*time.Millisecond {
		t.Fatal("source warm history test budget exceeded", elapsed)
	}
	put(n, "a.md")
	next, err := eng.Revisions(ctx, "w", v.ID, &path)
	if err != nil || next[0].ID != fmt.Sprintf("r%08d", n) || recoveryIndexMetaReads.Load() != reads+1 {
		t.Fatal("new entry was not learned exactly once", err, recoveryIndexMetaReads.Load()-reads)
	}
	cursor := next[1].ID
	older, err := eng.RevisionsPage(ctx, "w", v.ID, &path, &cursor)
	if err != nil || len(older) != n/stride-1 {
		t.Fatal(len(older), err)
	}
	t.Logf("revisions=%d warm=%s indexMetaReadsInitial=%d newEntryReads=%d", n, elapsed, reads, recoveryIndexMetaReads.Load()-reads)
}
func TestSourceFiveThousandRevisionListingUsesOnlyPathIndex(t *testing.T) {
	revisionListingScale(t, 5000)
}
