//go:build sqlite_fts5

package vault

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSourceEngineSearchesActualIndexedBody(t *testing.T) {
	eng, root := engineFixture(t)
	ctx := context.Background()
	v, e := eng.Register(ctx, "w", "Vault", &root, false)
	if e != nil {
		t.Fatal(e)
	}
	if e = eng.Scan(ctx, v.ID); e != nil {
		t.Fatal(e)
	}
	hits, e := eng.Search(ctx, "w", v.ID, SearchReq{Query: "charging"})
	if e != nil || len(hits) != 1 || hits[0].Path != "services/orders-api.md" {
		t.Fatal(hits, e)
	}
}

func TestSourceRestartBackfillsMissingFTSWithoutChangingFiles(t *testing.T) {
	eng, root := engineFixture(t)
	ctx := context.Background()
	v, err := eng.Register(ctx, "w", "Restart FTS", &root, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = eng.WriteNote(ctx, "w", v.ID, "a.md", "# A\noriginalneedle", nil); err != nil {
		t.Fatal(err)
	}
	if err = eng.Scan(ctx, v.ID); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(root, "a.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"DELETE FROM vault_fts", "DELETE FROM vault_fts_ids"} {
		if _, err = eng.store.pool.Writer.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	restarted, err := New(ctx, eng.store.pool, eng.options)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	if err = restarted.Scan(ctx, v.ID); err != nil {
		t.Fatal(err)
	}
	hits, err := restarted.Search(ctx, "w", v.ID, SearchReq{Query: "originalneedle"})
	if err != nil || len(hits) != 1 || hits[0].Path != "a.md" {
		t.Fatal(hits, err)
	}
	after, err := os.ReadFile(filepath.Join(root, "a.md"))
	if err != nil || string(before) != string(after) {
		t.Fatal("derived repair changed source", err)
	}
}
func TestSourceTransientFTSProbeFailureRemainsRetryableAndRepairsBothBodies(t *testing.T) {
	eng, root := engineFixture(t)
	ctx := context.Background()
	v, err := eng.Register(ctx, "w", "Retry FTS", &root, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = eng.WriteNote(ctx, "w", v.ID, "a.md", "# A\noriginalneedle", nil); err != nil {
		t.Fatal(err)
	}
	if err = eng.Scan(ctx, v.ID); err != nil {
		t.Fatal(err)
	}
	// Force an actual probe UPDATE failure without rejecting changed-note writes.
	for _, q := range []string{"DELETE FROM vault_fts WHERE rowid IN (SELECT rid FROM vault_fts_ids WHERE path='services/auth-api.md')", "DELETE FROM vault_fts_ids WHERE path='services/auth-api.md'"} {
		if _, err = eng.store.pool.Writer.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = eng.store.pool.Writer.ExecContext(ctx, "CREATE TRIGGER fail_fts_probe BEFORE UPDATE OF mtime_ns ON vault_notes WHEN NEW.path='services/auth-api.md' AND NEW.hash=OLD.hash AND NEW.mtime_ns=-1 BEGIN SELECT RAISE(ABORT,'fixture transient FTS probe'); END"); err != nil {
		t.Fatal(err)
	}
	eng.ftsState.Store(0)
	if _, err = eng.WriteNote(ctx, "w", v.ID, "a.md", "# A\nchangedneedle", nil); err != nil {
		t.Fatal(err)
	}
	if _, err = eng.WriteNote(ctx, "w", v.ID, "new.md", "# New\nnewneedle", nil); err != nil {
		t.Fatal(err)
	}
	if eng.ftsState.Load() != 0 {
		t.Fatal("transient failure became permanent", eng.ftsState.Load())
	}
	if _, err = eng.store.pool.Writer.ExecContext(ctx, "DROP TRIGGER fail_fts_probe"); err != nil {
		t.Fatal(err)
	}
	eng.ftsMu.Lock()
	eng.ftsFailed = time.Time{}
	eng.ftsMu.Unlock()
	if err = eng.Scan(ctx, v.ID); err != nil {
		t.Fatal(err)
	}
	for needle, path := range map[string]string{"changedneedle": "a.md", "newneedle": "new.md"} {
		hits, err := eng.Search(ctx, "w", v.ID, SearchReq{Query: needle})
		if err != nil || len(hits) != 1 || hits[0].Path != path {
			var body string
			_ = eng.store.pool.Reader.QueryRowContext(ctx, "SELECT body FROM vault_fts WHERE vault_id=? AND path=?", v.ID, path).Scan(&body)
			sigs, _ := eng.store.NoteSigs(ctx, v.ID)
			t.Fatalf("needle=%s hits=%v err=%v ftsstate=%d body=%q sig=%v", needle, hits, err, eng.ftsState.Load(), body, sigs)
		}
	}
	hits, err := eng.Search(ctx, "w", v.ID, SearchReq{Query: "originalneedle"})
	if err != nil || len(hits) != 0 {
		t.Fatal("stale body survived retry", hits, err)
	}
}
