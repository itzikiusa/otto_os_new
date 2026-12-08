//go:build darwin && cgo && vault_native && !otto_no_fsevents

package vault

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Coordinator-only native gate. No source daemon/profile or user vault is used.
func TestNativeVaultFSEventsExternalEditAndClose(t *testing.T) {
	eng, root := engineFixture(t)
	ctx := context.Background()
	v, e := eng.Register(ctx, "w", "Native fixture", &root, false)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = eng.WriteNote(ctx, "w", v.ID, "a.md", "# Before", nil); e != nil {
		t.Fatal(e)
	}
	if e = eng.Scan(ctx, v.ID); e != nil {
		t.Fatal(e)
	}
	if !eng.startWatch(v.ID, root) {
		t.Fatal("actual FSEvents stream unavailable")
	}
	if eng.staleAfter(v.ID) != 600 {
		t.Fatal("native watcher unhealthy")
	}
	if e = os.WriteFile(filepath.Join(root, "a.md"), []byte("# Native external edit longer"), 0600); e != nil {
		t.Fatal(e)
	}
	deadline := time.Now().Add(8 * time.Second)
	for {
		row, err := eng.store.NoteMeta(ctx, v.ID, "a.md")
		if err == nil && row.Title == "Native external edit longer" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("native event failed to publish actual index", row, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if e = eng.Unregister(ctx, "w", v.ID); e != nil {
		t.Fatal(e)
	}
	eng.mu.Lock()
	watch := eng.watches[v.ID]
	eng.mu.Unlock()
	if watch != nil {
		t.Fatal("unregistered stream retained")
	}
	// The source startup race: a stream created after the deletion must be retired.
	if !eng.startWatch(v.ID, root) {
		t.Fatal("second private stream unavailable")
	}
	if !eng.retiredWhileStarting(ctx, v.ID) {
		t.Fatal("deleted vault not retired")
	}
	eng.stopWatch(v.ID)
	eng.Close()
	raw, e := os.ReadFile(filepath.Join(root, "a.md"))
	if e != nil || string(raw) != "# Native external edit longer" {
		t.Fatal("unregister changed files", string(raw), e)
	}
}
