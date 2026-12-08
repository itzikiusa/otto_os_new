package improve

import (
	"context"
	"otto/internal/state"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
)

func TestSourceBootRecoveryBeforeEngineConstruction(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store, err := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ws, err := workspaces.New(store).EnsureScratch(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const doneTime = "2020-01-01T00:00:00Z"
	for _, row := range []struct {
		id, status       string
		detail, finished *string
	}{{"running", "running", nil, nil}, {"with-error", "running", func() *string { s := "prior diagnostic"; return &s }(), nil}, {"done", "done", nil, func() *string { s := doneTime; return &s }()}} {
		if _, err = store.Writer.Exec(`INSERT INTO improvement_runs(id,workspace_id,trigger,status,error,started_at,finished_at) VALUES(?,?,'manual',?,?,?,?)`, row.id, ws.ID, row.status, row.detail, doneTime, row.finished); err != nil {
			t.Fatal(err)
		}
	}
	count, err := FailOrphanedRuns(ctx, store)
	if err != nil || count != 2 {
		t.Fatal(count, err)
	}
	for _, id := range []string{"running", "with-error"} {
		var status, detail, finished string
		if err = store.Reader.QueryRow(`SELECT status,error,finished_at FROM improvement_runs WHERE id=?`, id).Scan(&status, &detail, &finished); err != nil || status != "failed" || finished == "" {
			t.Fatal(status, detail, finished, err)
		}
		want := "interrupted: the daemon restarted while this run was in progress"
		if id == "with-error" {
			want = "prior diagnostic"
		}
		if detail != want {
			t.Fatal(detail)
		}
	}
	var finished string
	if err = store.Reader.QueryRow(`SELECT finished_at FROM improvement_runs WHERE id='done'`).Scan(&finished); err != nil || finished != doneTime {
		t.Fatal(finished, err)
	}
	if count, err = FailOrphanedRuns(ctx, store); err != nil || count != 0 {
		t.Fatal(count, err)
	}
}
func TestBootRecoveryReportsFailuresWithoutEngineOrMutation(t *testing.T) {
	t.Parallel()
	if n, err := FailOrphanedRuns(context.Background(), nil); err == nil || n != 0 {
		t.Fatal(n, err)
	}
	if n, err := FailOrphanedRuns(context.Background(), &state.Store{}); err == nil || n != 0 {
		t.Fatal(n, err)
	}
	f := feedbackSetup(t, `{}`)
	if _, err := f.s.Writer.Exec(`INSERT INTO improvement_runs(id,workspace_id,trigger,status,started_at) VALUES('pending',?,'manual','running',?)`, f.ws, timestamp()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if n, err := FailOrphanedRuns(ctx, f.s); err == nil || n != 0 {
		t.Fatal(n, err)
	}
	if _, err := f.s.Writer.Exec(`CREATE TRIGGER private_recovery_failure BEFORE UPDATE ON improvement_runs BEGIN SELECT RAISE(ABORT,'private recovery failure'); END`); err != nil {
		t.Fatal(err)
	}
	if n, err := FailOrphanedRuns(context.Background(), f.s); err == nil || n != 0 || !strings.Contains(err.Error(), "private recovery failure") {
		t.Fatal(n, err)
	}
	var status string
	if err := f.s.Reader.QueryRow(`SELECT status FROM improvement_runs WHERE id='pending'`).Scan(&status); err != nil || status != "running" {
		t.Fatal(status, err)
	}
}
