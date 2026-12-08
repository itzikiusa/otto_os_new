//go:build (darwin || linux) && cgo

package sessionmanager

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"weak"

	"otto/internal/core"
	"otto/internal/pty"
	"otto/internal/workspaces"
)

func removedSlotFixture(t *testing.T) (*Manager, workspaces.Workspace) {
	t.Helper()
	// t.TempDir is the framework's captured per-test authority. Managed Go
	// scratch deliberately routes it independently of ambient os.TempDir(). The
	// returned numeric leaf and fixture leaves share the same unique test parent.
	anchor, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Dir(anchor)
	if !filepath.IsAbs(root) || !strings.HasPrefix(root, "/private/tmp/") || root == "/private/tmp" {
		t.Fatalf("canonical private framework root required: %q", root)
	}
	info, err := os.Lstat(root)
	if err != nil {
		t.Fatal(err)
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm() != 0700 || !ok || owner.Uid != uint32(os.Getuid()) {
		t.Fatalf("test-owned private ancestor required: %q mode=%v", root, info.Mode())
	}
	anchorInfo, err := os.Lstat(anchor)
	if err != nil || !anchorInfo.IsDir() || anchorInfo.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("framework-owned anchor invalid: %q %v", anchor, err)
	}
	m, repo, _, ws := fixture(t)
	paths := []string{m.options.Home, m.options.DataDir, ws.RootPath, sessionFixtureDatabase(t, repo.Pool())}
	canonical := make([]string, len(paths))
	for i, path := range paths {
		canonical[i], err = filepath.EvalSymlinks(path)
		if err != nil {
			t.Fatal(err)
		}
		relative, e := filepath.Rel(root, canonical[i])
		if e != nil || relative == "." || relative == ".." || filepath.IsAbs(relative) || strings.HasPrefix(relative, ".."+string(os.PathSeparator)) {
			t.Fatalf("fixture escaped exact framework-owned root %q: %q %v", root, canonical[i], e)
		}
	}
	// HOME, data and workspace must be distinct newly allocated framework leaves;
	// the database clone must remain below the fixture's exact private data leaf.
	if filepath.Dir(canonical[0]) != root || filepath.Dir(canonical[1]) != root || filepath.Dir(canonical[2]) != root || canonical[0] == canonical[1] || canonical[0] == canonical[2] || canonical[1] == canonical[2] || canonical[0] == anchor || canonical[1] == anchor || canonical[2] == anchor || !strings.HasPrefix(canonical[3], canonical[1]+string(os.PathSeparator)) {
		t.Fatalf("fixture authority leaves not independent: %#v", canonical)
	}

	return m, ws
}

// A weak pointer is an actual heap-lifetime observation, not a duplicate of
// the proposed registry deletion algorithm. No strong state pointer escapes.
func createAndRemoveSlotForLifetime(t *testing.T, m *Manager, ws workspaces.Workspace, index int) (string, weak.Pointer[sessionState]) {
	t.Helper()
	row := shell(t, m, ws, "while IFS= read -r line; do :; done")
	h := m.LiveHandle(row.ID)
	attach := m.Attach(row.ID)
	grid := m.GridWatch(row.ID)
	eviction := m.EvictSignal(row.ID)
	turn := m.HoldForTurn(row.ID)
	m.NoteInputAuthority(row.ID, attach.ConnID())
	m.NoteView(row.ID)
	m.mu.Lock()
	state := m.sessions[row.ID]
	if state == nil {
		m.mu.Unlock()
		t.Fatal("actual session did not own state")
	}
	probe := weak.Make(state)
	m.mu.Unlock()
	if err := m.Remove(context.Background(), row.ID); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := h.Wait(ctx); err != nil {
		t.Fatalf("removed process %d did not exit: %v", index, err)
	}
	if _, err := grid.Changed(ctx); !errors.Is(err, io.EOF) {
		t.Fatalf("removed grid observer remains open: %v", err)
	}
	if err := eviction.Recv(ctx); !errors.Is(err, io.EOF) {
		t.Fatalf("removed eviction observer remains open: %v", err)
	}
	// Owners from the removed generation may finish after removal. They must
	// clean their captured state without allocating a fresh slot for the ID.
	attach.Close()
	attach.Close()
	turn.Close()
	turn.Close()
	grid.Close()
	eviction.Close()
	m.PublishGrid(row.ID)
	m.NoteView(row.ID)
	m.RevertInputAuthority(row.ID, attach.ConnID(), nil)
	if m.IsLive(row.ID) || m.IsAttached(row.ID) {
		t.Fatal("removed session remains attached/live")
	}
	_, err := m.repo.Get(context.Background(), row.ID)
	var typed core.Error
	if !errors.As(err, &typed) || typed.Kind != core.NotFound {
		t.Fatalf("Remove did not delete actual row: %v", err)
	}
	return row.ID, probe
}

func removedSlotLifetimeGone(probes []weak.Pointer[sessionState]) bool {
	runtime.GC()
	for _, probe := range probes {
		if probe.Value() != nil {
			return false
		}
	}
	return true
}

func TestRemovedSlotsReleaseHeapOwnershipAfterRealProcessAndViewerChurn(t *testing.T) {
	m, ws := removedSlotFixture(t)
	survivor := shell(t, m, ws, "while IFS= read -r line; do :; done")
	survivorHandle := m.LiveHandle(survivor.ID)
	const count = 12
	ids := make([]string, 0, count)
	probes := make([]weak.Pointer[sessionState], 0, count)
	for i := 0; i < count; i++ {
		id, probe := createAndRemoveSlotForLifetime(t, m, ws, i)
		ids = append(ids, id)
		probes = append(probes, probe)
	}
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	collected := false
wait:
	for {
		if removedSlotLifetimeGone(probes) {
			collected = true
			break
		}
		select {
		case <-deadline.C:
			break wait
		case <-tick.C:
		}
	}
	m.mu.Lock()
	retainedOwners := 0
	for _, id := range ids {
		if m.sessions[id] != nil {
			retainedOwners++
		}
	}
	m.mu.Unlock()
	if m.LiveHandle(survivor.ID) != survivorHandle || !m.IsLive(survivor.ID) {
		t.Fatal("removing other sessions erased unrelated live ownership")
	}
	if err := m.Input(context.Background(), survivor.ID, []byte("still-owned\n")); err != nil {
		t.Fatalf("survivor lost input ownership: %v", err)
	}
	if !collected || retainedOwners != 0 {
		t.Fatalf("removed-session memory ownership retained after 12 real create/remove cycles and late callbacks: collected=%v registry_owners=%d", collected, retainedOwners)
	}
}

func TestRemovedSlotLateViewerCallbacksDoNotRecreateRegistryOwnership(t *testing.T) {
	m, ws := removedSlotFixture(t)
	id, _ := createAndRemoveSlotForLifetime(t, m, ws, 0)
	// Repeat real public late notifications: retention must not reappear merely
	// because a disconnected viewer's cleanup message arrives after deletion.
	for i := 0; i < 16; i++ {
		m.PublishGrid(id)
		m.NoteView(id)
		m.RevertInputAuthority(id, uint64(i), nil)
	}
	m.mu.Lock()
	retained := m.sessions[id] != nil
	m.mu.Unlock()
	if retained {
		t.Fatal("deleted session still owns or recreated a manager slot after late viewer callbacks")
	}
}

func TestRemoveQueuedRestartCannotRespawnAndLeavesUnrelatedSessionLive(t *testing.T) {
	m, ws := removedSlotFixture(t)
	row := shell(t, m, ws, "while IFS= read -r line; do :; done")
	survivor := shell(t, m, ws, "while IFS= read -r line; do :; done")
	handle := m.LiveHandle(row.ID)
	// Hold the real shared writer: Remove clears the generation before its row
	// delete waits for admission. Queue Restart at this exact lifecycle window.
	release := removedSlotBlockWriter(t, m)
	removed := make(chan error, 1)
	restarted := make(chan error, 1)
	removedJoined, restartedJoined, restartStarted := false, false, false
	defer func() {
		release()
		if !removedJoined {
			select {
			case <-removed:
			case <-time.After(5 * time.Second):
				t.Error("owned Remove failed to join on cleanup")
			}
		}
		if restartStarted && !restartedJoined {
			select {
			case <-restarted:
			case <-time.After(5 * time.Second):
				t.Error("owned Restart failed to join on cleanup")
			}
		}
	}()
	go func() { removed <- m.Remove(context.Background(), row.ID) }()
	eventually(t, "Remove did not retire original generation before SQL", func() bool { return m.LiveHandle(row.ID) == nil })
	spec := &pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", "while IFS= read -r line; do :; done"}, CWD: &ws.RootPath}
	restartStarted = true
	go removedSlotRunQueuedRestart(m, row.ID, spec, restarted)
	eventually(t, "restart did not queue behind Remove lifecycle", removedSlotRestartIsBlocked)
	release()
	select {
	case err := <-removed:
		removedJoined = true
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Remove failed to join after writer release")
	}
	select {
	case err := <-restarted:
		restartedJoined = true
		var typed core.Error
		if !errors.As(err, &typed) || typed.Kind != core.NotFound {
			t.Fatalf("queued restart survived deletion: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("queued restart failed to join")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := handle.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	if m.LiveHandle(row.ID) != nil || !m.IsLive(survivor.ID) {
		t.Fatal("generation cleanup resurrected removed session or erased survivor")
	}
}

func removedSlotBlockWriter(t *testing.T, m *Manager) func() {
	t.Helper()
	entered, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		done <- m.repo.Pool().WithWrite(context.Background(), func(*sql.Tx) error { close(entered); <-release; return nil })
	}()
	var once sync.Once
	unlock := func() {
		once.Do(func() {
			close(release)
			select {
			case err := <-done:
				if err != nil {
					t.Error(err)
				}
			case <-time.After(5 * time.Second):
				t.Error("owned blocked writer did not join")
			}
		})
	}
	t.Cleanup(unlock)
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		unlock()
		t.Fatal("owned writer failed to enter")
	}
	return unlock
}

// Observe the actual blocked lifecycle caller so this preservation control does
// not accidentally run Restart only after Remove has returned.
func removedSlotRunQueuedRestart(m *Manager, id string, spec *pty.CommandSpec, done chan<- error) {
	_, err := m.Restart(context.Background(), id, spec)
	done <- err
}
func removedSlotRestartIsBlocked() bool {
	buffer := make([]byte, 256*1024)
	n := runtime.Stack(buffer, true)
	for _, stack := range strings.Split(string(buffer[:n]), "\n\n") {
		if strings.Contains(stack, "removedSlotRunQueuedRestart") && strings.Contains(stack, "sessionmanager.(*Manager).Restart") && strings.Contains(stack, "lifecycleMutex).Lock") {
			return true
		}
	}
	return false
}
