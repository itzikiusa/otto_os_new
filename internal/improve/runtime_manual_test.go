package improve

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"otto/internal/chronotime"
	"otto/internal/core"
)

func manualEngine(t *testing.T) (*Engine, *feedbackFixture) {
	t.Helper()
	f := feedbackSetup(t, `{}`)
	feedback := f.service(t, proposalFunc(func(context.Context, string, string, string) (Proposal, error) {
		t.Fatal("manual file decision must not invoke a provider")
		return Proposal{}, nil
	}))
	engine, e := NewEngine(context.Background(), EngineOptions{Feedback: feedback})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { engine.Close(context.Background()) })
	return engine, f
}
func manualEdit(t *testing.T, f *feedbackFixture, path string, kind EditKind, before *string, after, status string) string {
	t.Helper()
	runID, id := core.NewID(), core.NewID()
	now := timestamp()
	if _, e := f.s.Writer.Exec(`INSERT INTO improvement_runs(id,workspace_id,trigger,status,started_at) VALUES(?,?,'manual','done',?)`, runID, f.ws, now); e != nil {
		t.Fatal(e)
	}
	if _, e := f.s.Writer.Exec(`INSERT INTO improvement_edits (`+editColumns+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, id, runID, f.ws, "memory", "MEMORY.md", path, string(kind), "low", status, "fixture", "[]", before, after, nil, nil, now); e != nil {
		t.Fatal(e)
	}
	return id
}
func TestSourceManualApproveAndRollbackBackupAtomicSymlink(t *testing.T) {
	t.Parallel()
	e, f := manualEngine(t)
	ctx := context.Background()
	real := filepath.Join(f.root, "real.md")
	link := filepath.Join(f.root, "MEMORY.md")
	if x := os.WriteFile(real, []byte("original"), 0600); x != nil {
		t.Fatal(x)
	}
	if x := os.Symlink(real, link); x != nil {
		t.Fatal(x)
	}
	before := "original"
	id := manualEdit(t, f, link, Modify, &before, "improved", "pending")
	backups := func(content string) int {
		files, _ := os.ReadDir(f.root)
		n := 0
		for _, entry := range files {
			if strings.Contains(entry.Name(), ".bak-") {
				b, _ := os.ReadFile(filepath.Join(f.root, entry.Name()))
				if string(b) == content {
					n++
				}
			}
		}
		return n
	}
	applied, x := e.ApproveEdit(ctx, id, "person")
	if x != nil || applied.Status != EditApplied {
		t.Fatal(applied, x)
	}
	info, x := os.Lstat(link)
	if x != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("symlink replaced", x)
	}
	raw, x := os.ReadFile(real)
	if x != nil || string(raw) != "improved" || backups("original") != 1 {
		t.Fatal(string(raw), backups("original"), x)
	}
	rolled, x := e.RollbackEdit(ctx, id, "person")
	if x != nil || rolled.Status != EditRolledBack {
		t.Fatal(rolled, x)
	}
	info, x = os.Lstat(link)
	if x != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("rollback replaced symlink", x)
	}
	raw, x = os.ReadFile(real)
	if x != nil || string(raw) != "original" || backups("improved") != 1 {
		t.Fatal(string(raw), backups("improved"), x)
	}
	files, _ := os.ReadDir(f.root)
	for _, file := range files {
		if strings.Contains(file.Name(), ".otto-tmp-") {
			t.Fatal("temporary write survived", file.Name())
		}
	}
}
func TestSourceManualRollbackRemovalPreservesRecreatedFile(t *testing.T) {
	t.Parallel()
	e, f := manualEngine(t)
	path := filepath.Join(f.root, "MEMORY.md")
	before := "original"
	id := manualEdit(t, f, path, Remove, &before, "", "applied")
	if x := os.WriteFile(path, []byte("new user work"), 0600); x != nil {
		t.Fatal(x)
	}
	result, x := e.RollbackEdit(context.Background(), id, "person")
	if x != nil || result.Status != EditConflict {
		t.Fatal(result, x)
	}
	raw, _ := os.ReadFile(path)
	if string(raw) != "new user work" {
		t.Fatal(string(raw))
	}
}
func TestSourceManualConcurrentRollbacksOneWinnerNoConflict(t *testing.T) {
	t.Parallel()
	for i := 0; i < 5; i++ {
		e, f := manualEngine(t)
		path := filepath.Join(f.root, "MEMORY.md")
		before := "original"
		id := manualEdit(t, f, path, Remove, &before, "", "applied")
		start := make(chan struct{})
		errs := make(chan error, 2)
		var wg sync.WaitGroup
		for _, actor := range []string{"agent", "person"} {
			wg.Add(1)
			go func(actor string) {
				defer wg.Done()
				<-start
				_, x := e.RollbackEdit(context.Background(), id, actor)
				errs <- x
			}(actor)
		}
		close(start)
		wg.Wait()
		a, b := <-errs, <-errs
		if (a == nil) == (b == nil) {
			t.Fatal("exactly one rollback must win", a, b)
		}
		loser := a
		if loser == nil {
			loser = b
		}
		if !strings.Contains(loser.Error(), "no longer applied") && !strings.Contains(loser.Error(), "only applied edits") {
			t.Fatal(loser)
		}
		row, x := e.GetEdit(context.Background(), id)
		if x != nil || row.Status != EditRolledBack {
			t.Fatal(row, x)
		}
		raw, _ := os.ReadFile(path)
		if string(raw) != "original" {
			t.Fatal(string(raw))
		}
	}
}
func TestSourceManualConcurrentApproveRejectOneWinner(t *testing.T) {
	t.Parallel()
	for i := 0; i < 5; i++ {
		e, f := manualEngine(t)
		path := filepath.Join(f.root, "MEMORY.md")
		before := "original"
		if x := os.WriteFile(path, []byte(before), 0600); x != nil {
			t.Fatal(x)
		}
		id := manualEdit(t, f, path, Remove, &before, "", "pending")
		start := make(chan struct{})
		errs := make(chan error, 2)
		go func() { <-start; _, x := e.ApproveEdit(context.Background(), id, "agent"); errs <- x }()
		go func() { <-start; _, x := e.RejectEdit(context.Background(), id, "person"); errs <- x }()
		close(start)
		a, b := <-errs, <-errs
		if (a == nil) == (b == nil) {
			t.Fatal("exactly one decision must win", a, b)
		}
		row, x := e.GetEdit(context.Background(), id)
		if x != nil {
			t.Fatal(x)
		}
		_, x = os.Stat(path)
		if row.Status == EditApplied && !os.IsNotExist(x) || row.Status == EditRejected && x != nil || row.Status != EditApplied && row.Status != EditRejected {
			t.Fatal(row.Status, x)
		}
	}
}
func TestSourceManualUnreadableRemovalTargetNeverApplied(t *testing.T) {
	t.Parallel()
	e, f := manualEngine(t)
	path := filepath.Join(f.root, "MEMORY.md")
	if x := os.Mkdir(path, 0700); x != nil {
		t.Fatal(x)
	}
	id := manualEdit(t, f, path, Remove, nil, "", "pending")
	if _, x := e.ApproveEdit(context.Background(), id, "person"); x == nil {
		t.Fatal("unreadable target reported approval")
	}
	row, x := e.GetEdit(context.Background(), id)
	if x != nil || row.Status != EditPending {
		t.Fatal(row, x)
	}
	info, x := os.Stat(path)
	if x != nil || !info.IsDir() {
		t.Fatal("directory target damaged", x)
	}
}
func TestSourceSchedulingDueStrictBoundaryAndFullU32Cadence(t *testing.T) {
	t.Parallel()
	now, x := chronotime.ParseRFC3339("2026-06-13T12:00:00Z")
	if x != nil {
		t.Fatal(x)
	}
	cfg := DefaultConfig()
	if IsDue(cfg, now) {
		t.Fatal("disabled was due")
	}
	cfg.Enabled = true
	if !IsDue(cfg, now) {
		t.Fatal("never-run enabled was not due")
	}
	future, _ := chronotime.ParseRFC3339("2026-06-13T13:00:00Z")
	cfg.NextRunAt = &future
	if IsDue(cfg, now) || !IsDue(cfg, future) {
		t.Fatal("due uses source <=")
	}
	cfg.CadenceMinutes = 0
	next, x := NextRun(cfg, now)
	if x != nil || next.RFC3339() != "2026-06-13T12:01:00+00:00" {
		t.Fatal(next.RFC3339(), x)
	}
	cfg.CadenceMinutes = ^uint32(0)
	next, x = NextRun(cfg, now)
	if x != nil || !next.After(now) {
		t.Fatal("full u32 minute cadence narrowed through Go duration", next, x)
	}
}
