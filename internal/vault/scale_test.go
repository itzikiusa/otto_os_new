package vault

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestSourceTwentyThousandIndexedNotesKeepWarmDirectoryReadsLocal(t *testing.T) {
	eng, root := engineFixture(t)
	ctx := context.Background()
	v, err := eng.Register(ctx, "w", "Metadata scale", &root, false)
	if err != nil {
		t.Fatal(err)
	}
	// The synthetic metadata and reader counter below require registration
	// to be fully joined, not merely overtaken by a foreground Scan.
	eng.tasks.Wait()
	if err = eng.Scan(ctx, v.ID); err != nil {
		t.Fatal(err)
	}
	base, err := eng.Dir(ctx, "w", v.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	for n := 0; n < 200; n++ {
		if err = os.Mkdir(filepath.Join(root, fmt.Sprintf("dir%d", n)), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err = eng.store.pool.WithWrite(ctx, func(tx *sql.Tx) error {
		stmt, err := tx.PrepareContext(ctx, "INSERT INTO vault_notes(vault_id,path,title) VALUES(?,?,?)")
		if err != nil {
			return err
		}
		defer stmt.Close()
		for n := 0; n < 20_000; n++ {
			if _, err = stmt.ExecContext(ctx, v.ID, fmt.Sprintf("dir%d/note%d.md", n%200, n), fmt.Sprintf("Note %d", n)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	eng.indexState(v.ID).invalidate()
	eng.lastScan(v.ID).Store(time.Now().Unix() + 3600)
	listing, err := eng.Dir(ctx, "w", v.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(listing.Entries) != len(base.Entries)+200 {
		t.Fatal("metadata directories missing", len(listing.Entries))
	}
	count := &countedReader{queryer: eng.store.reader}
	eng.store.reader = count
	for n := 0; n < 100; n++ {
		listing, err = eng.Dir(ctx, "w", v.ID, fmt.Sprintf("dir%d", n))
		if err != nil || len(listing.Entries) != 100 {
			t.Fatal(n, len(listing.Entries), err)
		}
	}
	// Warm reads need vault metadata only; no full note/link query is performed.
	if count.count.Load() != 100 {
		t.Fatal("warm directory read unexpectedly touched more tables", count.count.Load())
	}
	if _, err = eng.WriteNote(ctx, "w", v.ID, "local.md", "# Local delta", nil); err != nil {
		t.Fatal(err)
	}
	listing, err = eng.Dir(ctx, "w", v.ID, "dir199")
	if err != nil || len(listing.Entries) != 100 {
		t.Fatal(listing, err)
	}
}
func sourceScaleBudgets(t *testing.T, n int, readBudget time.Duration) {
	t.Helper()
	eng, root := engineFixture(t)
	ctx := context.Background()
	if err := os.Mkdir(filepath.Join(root, "bulk"), 0700); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		body := fmt.Sprintf("---\ntitle: Note %d\ntags: [t%d]\n---\nSynthetic note %d. Links [[note-%d]].\n", i, i%50, i, (i+1)%n)
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("bulk/note-%d.md", i)), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	id, err := eng.store.CreateVault(ctx, "w", "Scale", root, false)
	if err != nil {
		t.Fatal(err)
	}
	var commits atomic.Int64
	eng.store.indexCommitHook = func() { commits.Add(1) }
	started := time.Now()
	if err = eng.Scan(ctx, id); err != nil {
		t.Fatal(err)
	}
	cold := time.Since(started)
	if commits.Load() > int64(n/200+5) {
		t.Fatal("cold scan lost batched note publication", commits.Load(), n)
	}
	var worst [3]time.Duration
	for i := 0; i < 20; i++ {
		k := (i * 331) % n
		started = time.Now()
		switches, err := eng.Switcher(ctx, "w", id, fmt.Sprintf("Note %d", k))
		if err != nil || len(switches) == 0 {
			t.Fatal(switches, err)
		}
		worst[0] = max(worst[0], time.Since(started))
		started = time.Now()
		if _, err = eng.Search(ctx, "w", id, SearchReq{Query: fmt.Sprintf("Synthetic %d", k), Limit: 20}); err != nil {
			t.Fatal(err)
		}
		worst[1] = max(worst[1], time.Since(started))
		started = time.Now()
		if _, err = eng.Note(ctx, "w", id, fmt.Sprintf("bulk/note-%d.md", k)); err != nil {
			t.Fatal(err)
		}
		worst[2] = max(worst[2], time.Since(started))
	}
	started = time.Now()
	for i := 0; i < 10; i++ {
		if _, err = eng.Status(ctx, "w", id); err != nil {
			t.Fatal(err)
		}
	}
	status := time.Since(started)
	t.Logf("notes=%d cold=%s commits=%d worstswitch=%s search=%s note=%s status10=%s", n, cold, commits.Load(), worst[0], worst[1], worst[2], status)
	for _, duration := range worst {
		if duration >= readBudget {
			t.Fatal("source hot-read budget exceeded", worst, readBudget)
		}
	}
	if status >= readBudget*2 {
		t.Fatal("source status budget exceeded", status, readBudget)
	}
}
func TestSourceOneThousandNotesHotReadsWithinBudget(t *testing.T) {
	sourceScaleBudgets(t, 1000, 500*time.Millisecond)
}
