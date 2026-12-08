package vault

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSourceBacklinksWindowHydratesOnlySelectedSourcesAndReusesHash(t *testing.T) {
	eng, root := engineFixture(t)
	ctx := context.Background()
	if e := os.WriteFile(filepath.Join(root, "target.md"), []byte("# Target"), 0600); e != nil {
		t.Fatal(e)
	}
	for _, name := range []string{"one", "two", "three"} {
		if e := os.WriteFile(filepath.Join(root, name+".md"), []byte("# "+name+"\nMentions [[target]] with "+name), 0600); e != nil {
			t.Fatal(e)
		}
	}
	v, e := eng.Register(ctx, "w", "Vault", &root, false)
	if e != nil {
		t.Fatal(e)
	}
	if e = eng.Scan(ctx, v.ID); e != nil {
		t.Fatal(e)
	}
	waitScans(t, eng)
	all, e := eng.BacklinksContextWindow(ctx, "w", v.ID, "target.md", 1, 1)
	if e != nil || len(all) != 3 || all[0].Context != "" || all[1].Context == "" || all[2].Context != "" {
		t.Fatal(all, e)
	}
	source := all[1].Path
	if e = os.Remove(filepath.Join(root, source)); e != nil {
		t.Fatal(e)
	}
	again, e := eng.BacklinksContextWindow(ctx, "w", v.ID, "target.md", 1, 1)
	if e != nil || again[1].Context != all[1].Context {
		t.Fatal("cached context lost", again, e)
	}
	other, e := eng.BacklinksContextWindow(ctx, "w", v.ID, "target.md", 0, 100)
	if e != nil || other[0].Context == "" || other[2].Context == "" {
		t.Fatal(other, e)
	}
	if e = eng.Scan(ctx, v.ID); e != nil {
		t.Fatal(e)
	}
	other, e = eng.Backlinks(ctx, "w", v.ID, "target.md")
	if e != nil || len(other) != 2 {
		t.Fatal(other, e)
	}
	for _, entry := range other {
		if !strings.Contains(entry.Context, "Mentions") {
			t.Fatal(entry)
		}
	}
}
func TestSourceStatusTokensCachedCountsAndTrackedRecoveryWarning(t *testing.T) {
	eng, root := engineFixture(t)
	ctx := context.Background()
	v, e := eng.Register(ctx, "w", "Vault", &root, false)
	if e != nil {
		t.Fatal(e)
	}
	if e = eng.Scan(ctx, v.ID); e != nil {
		t.Fatal(e)
	}
	waitScans(t, eng)
	counter := &countedReader{queryer: eng.store.reader}
	eng.store.reader = counter
	st, e := eng.Status(ctx, "w", v.ID)
	if e != nil || st.Generation == nil || st.GraphGeneration == nil || st.Notes != 5 || len(st.TrackedRecovery) != 0 {
		t.Fatal(st, e)
	}
	counter.count.Store(0)
	again, e := eng.Status(ctx, "w", v.ID)
	if e != nil || *again.Generation != *st.Generation || counter.count.Load() != 1 {
		t.Fatal(again, e, counter.count.Load())
	}
}

func TestSourceUnregisterReleasesStatusAndLookupCaches(t *testing.T) {
	eng, root := engineFixture(t)
	ctx := context.Background()
	v, e := eng.Register(ctx, "w", "Vault", &root, false)
	if e != nil {
		t.Fatal(e)
	}
	if e = eng.Scan(ctx, v.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = eng.Status(ctx, "w", v.ID); e != nil {
		t.Fatal(e)
	}
	waitScans(t, eng)
	if e = eng.Unregister(ctx, "w", v.ID); e != nil {
		t.Fatal(e)
	}
	eng.mu.Lock()
	_, status := eng.statusCounts[v.ID]
	_, cells := eng.cells[v.ID]
	_, indexes := eng.indexes[v.ID]
	eng.mu.Unlock()
	if status || cells || indexes {
		t.Fatal("unregistered cache retained", status, cells, indexes)
	}
}
func TestCanceledTrackedProbeDoesNotPublishAnEmptyCachedFact(t *testing.T) {
	_, root := engineFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_ = trackedRecovery(ctx, root)
	trackedRecoveryCache.Lock()
	_, exists := trackedRecoveryCache.entries[root]
	trackedRecoveryCache.Unlock()
	if exists {
		t.Fatal("aborted probe cached an unobserved empty result")
	}
}
