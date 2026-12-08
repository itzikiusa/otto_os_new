package vault

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func waitReady(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatal("controlled source boundary not reached")
	}
}
func pauseScanOnce(e *Engine) (<-chan struct{}, func()) {
	ready, resume := make(chan struct{}), make(chan struct{})
	var once sync.Once
	// These fixtures disable watchers. Join accepted registration/scan work
	// before installing a request-owned hook so another scan cannot consume it.
	e.tasks.Wait()
	e.mu.Lock()
	e.scanHook = func(*WalkResult) { close(ready); <-resume }
	e.mu.Unlock()
	return ready, func() { once.Do(func() { close(resume) }) }
}
func TestSourceColdHydrationSerializesRealSave(t *testing.T) {
	eng, root := engineFixture(t)
	ctx := context.Background()
	v, err := eng.Register(ctx, "w", "Hydration", &root, false)
	if err != nil {
		t.Fatal(err)
	}
	// The cold hydration hook belongs to the explicit read below, after
	// registration has joined; a synchronous Scan does not join KickScan.
	eng.tasks.Wait()
	if err = eng.Scan(ctx, v.ID); err != nil {
		t.Fatal(err)
	}
	s := eng.indexState(v.ID)
	s.invalidate()
	ready, resume := make(chan struct{}), make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(resume) }) }
	defer release()
	s.hookMu.Lock()
	s.hydrationHook = func() { close(ready); <-resume }
	s.hookMu.Unlock()
	read := make(chan error, 1)
	go func() { _, err := eng.Dir(ctx, "w", v.ID, ""); read <- err }()
	waitReady(t, ready)
	write := make(chan error, 1)
	go func() { _, err := eng.WriteNote(ctx, "w", v.ID, "new.md", "# New", nil); write <- err }()
	select {
	case err := <-write:
		t.Fatal("save escaped hydration gate", err)
	case <-time.After(20 * time.Millisecond):
	}
	release()
	if err = <-read; err != nil {
		t.Fatal(err)
	}
	if err = <-write; err != nil {
		t.Fatal(err)
	}
	n, err := eng.store.NoteMeta(ctx, v.ID, "new.md")
	if err != nil || n.Title != "New" {
		t.Fatal(n, err)
	}
	s.cacheMu.RLock()
	_, found := s.cache.records["new.md"]
	s.cacheMu.RUnlock()
	if !found {
		t.Fatal("hydration clobbered accepted save")
	}
}
func TestSourcePausedScanCannotOverwriteAPIDeltaAndPendingKickIsDrained(t *testing.T) {
	eng, root := engineFixture(t)
	ctx := context.Background()
	v, err := eng.Register(ctx, "w", "Fence", &root, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = eng.WriteNote(ctx, "w", v.ID, "a.md", "# Initial", nil); err != nil {
		t.Fatal(err)
	}
	if err = eng.Scan(ctx, v.ID); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "a.md"), []byte("# External old"), 0600); err != nil {
		t.Fatal(err)
	}
	ready, resume := pauseScanOnce(eng)
	defer resume()
	answer := make(chan error, 1)
	go func() { answer <- eng.Scan(ctx, v.ID) }()
	waitReady(t, ready)
	if _, err = eng.WriteNote(ctx, "w", v.ID, "a.md", "# API newest", nil); err != nil {
		t.Fatal(err)
	}
	if _, err = eng.WriteNote(ctx, "w", v.ID, "new.md", "# New", nil); err != nil {
		t.Fatal(err)
	}
	resume()
	if err = <-answer; err != nil {
		t.Fatal(err)
	}
	n, err := eng.store.NoteMeta(ctx, v.ID, "a.md")
	if err != nil || n.Title != "API newest" {
		t.Fatal(n, err)
	}
	ready, resume = pauseScanOnce(eng)
	defer resume()
	eng.KickScan(v.ID)
	waitReady(t, ready)
	if err = os.WriteFile(filepath.Join(root, "late.md"), []byte("# Late arrival"), 0600); err != nil {
		t.Fatal(err)
	}
	eng.KickScan(v.ID)
	resume()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err = eng.store.NoteMeta(ctx, v.ID, "late.md"); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("pending kick was lost", err)
		}
		time.Sleep(time.Millisecond)
	}
}
func TestSourceIncompleteAndReappearedWalkPreserveIndexedRows(t *testing.T) {
	for _, reappear := range []bool{false, true} {
		t.Run(map[bool]string{false: "incomplete", true: "reappeared"}[reappear], func(t *testing.T) {
			eng, root := engineFixture(t)
			ctx := context.Background()
			v, err := eng.Register(ctx, "w", "Prune", &root, false)
			if err != nil {
				t.Fatal(err)
			}
			// Register schedules an initial KickScan. Join its accepted worker
			// before changing the file and installing a one-shot request hook;
			// a synchronous Scan can otherwise overtake and leave that worker
			// to consume the hook. Watchers are disabled in this fixture.
			eng.tasks.Wait()
			if _, err = eng.WriteNote(ctx, "w", v.ID, "a.md", "# Original", nil); err != nil {
				t.Fatal(err)
			}
			if err = eng.Scan(ctx, v.ID); err != nil {
				t.Fatal(err)
			}
			if err = os.Remove(filepath.Join(root, "a.md")); err != nil {
				t.Fatal(err)
			}
			eng.mu.Lock()
			eng.scanHook = func(walk *WalkResult) {
				if reappear {
					if err := os.WriteFile(filepath.Join(root, "a.md"), []byte("# Returned"), 0600); err != nil {
						t.Error(err)
					}
				} else {
					walk.Complete = false
				}
			}
			eng.mu.Unlock()
			if err = eng.Scan(ctx, v.ID); err == nil {
				t.Fatal("incomplete scan reported success")
			}
			if _, err = eng.store.NoteMeta(ctx, v.ID, "a.md"); err != nil {
				t.Fatal("original row pruned", err)
			}
			if reappear {
				if err = eng.Scan(ctx, v.ID); err != nil {
					t.Fatal(err)
				}
				n, err := eng.store.NoteMeta(ctx, v.ID, "a.md")
				if err != nil || n.Title != "Returned" {
					t.Fatal(n, err)
				}
			}
		})
	}
}
func TestSourceCanceledCommittedPublicationsInvalidateEveryCache(t *testing.T) {
	for _, kind := range []string{"note", "add_file", "remove_file", "remove_note"} {
		t.Run(kind, func(t *testing.T) {
			eng, root := engineFixture(t)
			ctx := context.Background()
			v, err := eng.Register(ctx, "w", "Cancel", &root, false)
			if err != nil {
				t.Fatal(err)
			}
			// Register owns an asynchronous initial KickScan. A synchronous Scan
			// alone can overtake that worker at scanLock, so positively join the
			// accepted registration work before installing a request-only hook.
			// This fixture disables watchers and has no concurrent producers here.
			eng.tasks.Wait()
			path := "artifact.json"
			if kind == "note" || kind == "remove_note" {
				path = "a.md"
				if _, err = eng.WriteNote(ctx, "w", v.ID, path, "# Before", nil); err != nil {
					t.Fatal(err)
				}
			}
			if kind == "remove_file" {
				if _, err = eng.WriteTextFile(ctx, "w", v.ID, path, "{}", nil); err != nil {
					t.Fatal(err)
				}
			}
			if err = eng.Scan(ctx, v.ID); err != nil {
				t.Fatal(err)
			}
			if kind == "add_file" {
				err = os.WriteFile(filepath.Join(root, path), []byte("{}"), 0600)
			} else if kind != "note" {
				err = os.Remove(filepath.Join(root, path))
			}
			if err != nil {
				t.Fatal(err)
			}
			s := eng.indexState(v.ID)
			ready := make(chan struct{})
			request, cancel := context.WithCancel(ctx)
			defer cancel()
			s.hookMu.Lock()
			s.publicationHook = func(ctx context.Context) error { close(ready); <-ctx.Done(); return ctx.Err() }
			s.hookMu.Unlock()
			answer := make(chan error, 1)
			go func() {
				if kind == "note" {
					_, err := eng.WriteNote(request, "w", v.ID, path, "# Committed", nil)
					answer <- err
				} else {
					answer <- eng.Scan(request, v.ID)
				}
			}()
			waitReady(t, ready)
			if kind == "note" {
				n, err := eng.store.NoteMeta(ctx, v.ID, path)
				if err != nil || n.Title != "Committed" {
					t.Fatal("boundary is before SQL commit", n, err)
				}
			}
			cancel()
			if err = <-answer; !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			s.cacheMu.RLock()
			stale := s.cache != nil
			s.cacheMu.RUnlock()
			if stale || eng.lastScan(v.ID).Load() != 0 {
				t.Fatal("canceled commit left an apparently fresh cache")
			}
			if err = eng.Scan(ctx, v.ID); err != nil {
				t.Fatal(err)
			}
			s.cacheMu.RLock()
			record, present := s.cache.records[path]
			s.cacheMu.RUnlock()
			want := kind == "note" || kind == "add_file"
			if present != want {
				t.Fatal(kind, present, want)
			}
			if kind == "note" && (record.Title == nil || *record.Title != "Committed") {
				t.Fatal(record)
			}
		})
	}
}

func TestSourceFailedDerivedPublicationKeepsDiskAndRetriesRepair(t *testing.T) {
	eng, root := engineFixture(t)
	ctx := context.Background()
	v, err := eng.Register(ctx, "w", "Atomic derived", &root, false)
	if err != nil {
		t.Fatal(err)
	}
	before, err := eng.WriteNote(ctx, "w", v.ID, "a.md", "# Before\n[[target]]", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = eng.Scan(ctx, v.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = eng.store.pool.Writer.ExecContext(ctx, "CREATE TRIGGER reject_vault_tags BEFORE INSERT ON vault_tags BEGIN SELECT RAISE(FAIL,'fixture indexing failure'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err = eng.WriteNote(ctx, "w", v.ID, "a.md", "# After #new", &before.Hash); err == nil {
		t.Fatal("index failure accepted")
	}
	raw, err := os.ReadFile(filepath.Join(root, "a.md"))
	if err != nil || string(raw) != "# After #new" {
		t.Fatal(string(raw), err)
	}
	old, err := eng.store.NoteMeta(ctx, v.ID, "a.md")
	if err != nil || old.Hash != before.Hash {
		t.Fatal("partial derived replacement", old, err)
	}
	links, err := eng.store.Outgoing(ctx, v.ID, "a.md")
	if err != nil || len(links) != 1 {
		t.Fatal("link transaction was not rolled back", links, err)
	}
	if _, err = eng.store.pool.Writer.ExecContext(ctx, "DROP TRIGGER reject_vault_tags"); err != nil {
		t.Fatal(err)
	}
	if err = eng.Scan(ctx, v.ID); err != nil {
		t.Fatal(err)
	}
	fixed, err := eng.store.NoteMeta(ctx, v.ID, "a.md")
	if err != nil || fixed.Hash != digest(raw) {
		t.Fatal(fixed, err)
	}
	if _, err = eng.store.pool.Writer.ExecContext(ctx, "CREATE TRIGGER reject_vault_file BEFORE INSERT ON vault_files BEGIN SELECT RAISE(ABORT,'fixture artifact failure'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err = eng.WriteTextFile(ctx, "w", v.ID, "artifact.json", "{}", nil); err == nil {
		t.Fatal("artifact index failure accepted")
	}
	state := eng.indexState(v.ID)
	state.cacheMu.RLock()
	warm := state.cache != nil
	state.cacheMu.RUnlock()
	if warm || eng.lastScan(v.ID).Load() != 0 {
		t.Fatal("failed artifact retained fresh cache")
	}
	if _, err = eng.store.pool.Writer.ExecContext(ctx, "DROP TRIGGER reject_vault_file"); err != nil {
		t.Fatal(err)
	}
	if err = eng.Scan(ctx, v.ID); err != nil {
		t.Fatal(err)
	}
	state.cacheMu.RLock()
	_, found := state.cache.records["artifact.json"]
	state.cacheMu.RUnlock()
	if !found {
		t.Fatal("repair did not publish landed artifact")
	}
}
func TestSourceBasenameCandidateChangesReconcileExistingIncoming(t *testing.T) {
	eng, root := engineFixture(t)
	ctx := context.Background()
	v, err := eng.Register(ctx, "w", "Candidates", &root, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = eng.WriteNote(ctx, "w", v.ID, "x/Topic.md", "# One", nil); err != nil {
		t.Fatal(err)
	}
	if _, err = eng.WriteNote(ctx, "w", v.ID, "ref.md", "[[Topic]]", nil); err != nil {
		t.Fatal(err)
	}
	check := func(want *string) {
		t.Helper()
		rows, err := eng.store.Outgoing(ctx, v.ID, "ref.md")
		if err != nil || len(rows) != 1 || !equalStringPtr(rows[0].DstPath, want) {
			t.Fatal(rows, err)
		}
	}
	path := "x/Topic.md"
	check(&path)
	if _, err = eng.WriteNote(ctx, "w", v.ID, "y/Topic.md", "# Two", nil); err != nil {
		t.Fatal(err)
	}
	check(nil)
	if err = eng.DeleteNote(ctx, "w", v.ID, "y/Topic.md"); err != nil {
		t.Fatal(err)
	}
	check(&path)
}

func TestSourceFolderRenameFencesDescendantsAndUnregisterRetiresPausedScan(t *testing.T) {
	for _, remove := range []bool{false, true} {
		t.Run(map[bool]string{false: "folder", true: "unregister"}[remove], func(t *testing.T) {
			eng, root := engineFixture(t)
			ctx := context.Background()
			v, err := eng.Register(ctx, "w", "Lifetime", &root, false)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = eng.WriteNote(ctx, "w", v.ID, "old/child.md", "# Child", nil); err != nil {
				t.Fatal(err)
			}
			if err = eng.Scan(ctx, v.ID); err != nil {
				t.Fatal(err)
			}
			s := eng.indexState(v.ID)
			ready, resume := pauseScanOnce(eng)
			defer resume()
			scanner := make(chan error, 1)
			go func() { scanner <- eng.Scan(ctx, v.ID) }()
			waitReady(t, ready)
			if remove {
				if err = eng.Unregister(ctx, "w", v.ID); err != nil {
					t.Fatal(err)
				}
				resume()
				if err = <-scanner; err == nil {
					t.Fatal("retired scan reported success")
				}
				if _, err = eng.store.GetVault(ctx, v.ID); err == nil {
					t.Fatal("deleted row resurrected")
				}
				eng.mu.Lock()
				slot := eng.indexes[v.ID]
				eng.mu.Unlock()
				if slot != nil {
					t.Fatal("retired cache retained")
				}
				return
			}
			rename := make(chan error, 1)
			go func() { _, err := eng.Rename(ctx, "w", v.ID, "old", "new"); rename <- err }()
			deadline := time.Now().Add(3 * time.Second)
			for {
				if _, err = os.Stat(filepath.Join(root, "new/child.md")); err == nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("physical rename not reached", err)
				}
				time.Sleep(time.Millisecond)
			}
			oldFence, newFence := s.changedSince("old/child.md", 0), s.changedSince("new/child.md", 0)
			resume()
			_ = <-scanner
			if err = <-rename; err != nil {
				t.Fatal(err)
			}
			if !oldFence || !newFence {
				t.Fatal("folder epochs failed to cover descendants")
			}
			if _, err = eng.store.NoteMeta(ctx, v.ID, "old/child.md"); err == nil {
				t.Fatal("old descendant row survived")
			}
			n, err := eng.store.NoteMeta(ctx, v.ID, "new/child.md")
			if err != nil || n.Title != "Child" {
				t.Fatal(n, err)
			}
		})
	}
}

func TestSourcePausedScanFixtureJoinsAcceptedRegistrationBeforeReplacingHook(t *testing.T) {
	eng, root := engineFixture(t)
	ctx := context.Background()
	registrationReady, registrationResume := make(chan struct{}), make(chan struct{})
	var once sync.Once
	releaseRegistration := func() { once.Do(func() { close(registrationResume) }) }
	defer releaseRegistration()
	eng.mu.Lock()
	eng.scanHook = func(*WalkResult) { close(registrationReady); <-registrationResume }
	eng.mu.Unlock()
	v, err := eng.Register(ctx, "w", "Hook ownership", &root, false)
	if err != nil {
		t.Fatal(err)
	}
	waitReady(t, registrationReady)
	type fixtureHook struct {
		ready  <-chan struct{}
		resume func()
	}
	installed := make(chan fixtureHook, 1)
	installing := make(chan struct{})
	go func() {
		close(installing)
		ready, resume := pauseScanOnce(eng)
		installed <- fixtureHook{ready, resume}
	}()
	waitReady(t, installing)
	select {
	case hook := <-installed:
		hook.resume()
		t.Fatal("request hook installed before accepted registration joined")
	case <-time.After(20 * time.Millisecond):
	}
	releaseRegistration()
	var hook fixtureHook
	select {
	case hook = <-installed:
	case <-time.After(3 * time.Second):
		t.Fatal("request hook did not install after registration joined")
	}
	defer hook.resume()
	answer := make(chan error, 1)
	go func() { answer <- eng.Scan(ctx, v.ID) }()
	waitReady(t, hook.ready)
	hook.resume()
	if err = <-answer; err != nil {
		t.Fatal(err)
	}
}
