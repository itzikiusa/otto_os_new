package sessionmanager

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"otto/internal/activityrepo"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
)

// Root supplies owned Go scratch. Never launch providers or open
// host state. fixture clones a real migrated Store; this creates only DB rows.
func activityBoundFixture(t *testing.T) (*Manager, string) {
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
	row, err := repo.Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: ws.ID, Kind: sessionmodel.Agent, Provider: "synthetic-no-process", Title: "private activity admission", CWD: ws.RootPath, CreatedBy: "owner"})
	if err != nil {
		t.Fatal(err)
	}
	m.options.Activity = activityrepo.New(repo.Pool())
	return m, row.ID
}

func activityBoundWriter(t *testing.T, m *Manager) func() {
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
				t.Error("private writer did not join")
			}
		})
	}
	t.Cleanup(unlock)
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		unlock()
		t.Fatal("private writer failed to enter")
	}
	return unlock
}

func TestActivityQueueBackpressuresBlockedWriterAndFlushesEveryAcceptedRecord(t *testing.T) {
	m, id := activityBoundFixture(t)
	release := activityBoundWriter(t, m)
	const count = 512
	returned := make(chan int, count)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < count; i++ {
			m.RecordUserMessage(context.Background(), id, fmt.Sprintf("record-%03d", i))
			returned <- i
		}
	}()
	// One record should be accepted promptly even with the SQLite writer held.
	select {
	case <-returned:
	case <-time.After(time.Second):
		release()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("producer join timed out after release")
		}
		t.Fatal("unsaturated trail admission blocked on SQLite")
	}
	n := 1
	timer := time.NewTimer(200 * time.Millisecond)
waiting:
	for {
		select {
		case <-returned:
			n++
		case <-timer.C:
			break waiting
		}
	}
	release()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("backpressured producer failed to join after writer release")
	}
	m.closeActivityTasks()
	rows, err := m.options.Activity.ListTrail(context.Background(), id, -1)
	if err != nil || len(rows) != count {
		t.Fatalf("accepted jobs lost: persisted=%d want=%d err=%v", len(rows), count, err)
	}
	seen := make(map[string]bool, count)
	for _, row := range rows {
		if seen[row.Summary] {
			t.Fatalf("duplicate record %q", row.Summary)
		}
		seen[row.Summary] = true
	}
	for i := 0; i < count; i++ {
		if !seen[fmt.Sprintf("record-%03d", i)] {
			t.Fatalf("missing record %d", i)
		}
	}
	// Fixed worker + queue must retain <=65 accepted jobs during a writer stall.
	// This assertion fails current per-message goroutine behavior after cleanup.
	if n > 65 {
		t.Fatalf("unbounded activity admission under blocked writer: %d records returned; maximum 64 queued + 1 worker", n)
	}
}

func TestActivityQueueAcceptedMessageSurvivesCallerCancelAndCloseDrains(t *testing.T) {
	m, id := activityBoundFixture(t)
	release := activityBoundWriter(t, m)
	ctx, cancel := context.WithCancel(context.Background())
	m.RecordUserMessage(ctx, id, "accepted-before-cancel")
	cancel()
	m.RecordUserMessage(ctx, id, "accepted-input-recorded-after-cancel")
	stopped := make(chan struct{})
	go func() { m.closeActivityTasks(); close(stopped) }()
	premature := false
	select {
	case <-stopped:
		premature = true
	case <-time.After(100 * time.Millisecond):
	}
	release()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("close did not join accepted record")
	}
	rows, err := m.options.Activity.ListTrail(context.Background(), id, -1)
	if err != nil || len(rows) != 2 {
		t.Fatalf("accepted-write context semantics changed: %#v %v", rows, err)
	}
	seen := map[string]bool{}
	for _, row := range rows {
		seen[row.Summary] = true
	}
	if !seen["accepted-before-cancel"] || !seen["accepted-input-recorded-after-cancel"] {
		t.Fatalf("accepted records changed: %#v", rows)
	}
	if premature {
		t.Fatal("close returned while accepted SQL write remained blocked")
	}
	m.RecordUserMessage(context.Background(), id, "closed-not-accepted")
	rows, err = m.options.Activity.ListTrail(context.Background(), id, -1)
	if err != nil || len(rows) != 2 {
		t.Fatalf("post-close activity admitted: %#v %v", rows, err)
	}
}

// Recording follows successful PTY input at production relay/broadcast/turn
// callers. Cancellation of that input request cannot revoke its activity record.
func TestActivityQueueFullAdmissionPreservesRecordsAfterCallerCancellation(t *testing.T) {
	m, id := activityBoundFixture(t)
	release := activityBoundWriter(t, m)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 512; i++ {
			m.RecordUserMessage(ctx, id, fmt.Sprintf("input-accepted-%03d", i))
		}
	}()
	premature := false
	select {
	case <-done:
		premature = true
	case <-time.After(200 * time.Millisecond):
	}
	release()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("backpressured producer failed to join after release")
	}
	m.closeActivityTasks()
	rows, err := m.options.Activity.ListTrail(context.Background(), id, -1)
	if err != nil || len(rows) != 512 {
		t.Fatalf("caller cancellation discarded accepted input records: %d rows, %v", len(rows), err)
	}
	if premature {
		t.Fatal("full activity admission returned without backpressure while writer was held")
	}
}

func TestActivityQueueRecordsRealSubmittedInputAfterRequestCancellation(t *testing.T) {
	m, _ := activityBoundFixture(t)
	ws, err := m.repo.Workspace(context.Background(), "ws")
	if err != nil {
		t.Fatal(err)
	}
	row := shell(t, m, ws, `stty raw -echo; printf ready; cat > accepted-input.bytes`)
	eventually(t, "private PTY not ready", func() bool { return slices.Contains(m.LiveHandle(row.ID).ScreenRows(), "ready") })
	release := activityBoundWriter(t, m)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	const prompt = "accepted real input"
	if err = m.SubmitText(ctx, row.ID, prompt); err != nil {
		release()
		t.Fatal(err)
	}
	expected := string(BracketedPaste(prompt)) + "\r"
	eventually(t, "successful submit did not deliver exact bytes", func() bool {
		b, _ := os.ReadFile(filepath.Join(ws.RootPath, "accepted-input.bytes"))
		return string(b) == expected
	})
	cancel() // successful command is irreversible even though the request ended.
	m.RecordUserMessage(ctx, row.ID, prompt)
	stopped := make(chan struct{})
	go func() { m.closeActivityTasks(); close(stopped) }()
	premature := false
	select {
	case <-stopped:
		premature = true
	case <-time.After(100 * time.Millisecond):
	}
	release()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("close did not join accepted input record")
	}
	rows, err := m.options.Activity.ListTrail(context.Background(), row.ID, -1)
	if err != nil || len(rows) != 1 || rows[0].Summary != prompt {
		t.Fatalf("successful PTY input lost its trail after cancellation: %#v %v", rows, err)
	}
	if premature {
		t.Fatal("close returned before submitted-input activity drained")
	}
}
