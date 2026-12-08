package automation

import (
	"context"
	"io/fs"
	"otto/internal/chronotime"
	"path/filepath"
	"testing"
)

func TestScheduledFinishResultAfterCancelPreservesReportAndCursor(t *testing.T) {
	svc, opts := scheduledServiceFixture(t)
	r := opts.Tasks
	ctx := context.Background()
	task := taskFixture(t, r)
	must(t, r.SetLastStatus(ctx, task.ID, "canceled"))
	beforeTask, e := r.Get(ctx, task.ID)
	must(t, e)

	run, e := r.CreateRun(ctx, NewRun{TaskID: task.ID, WorkspaceID: "ws", Trigger: "schedule"})
	must(t, e)
	_, e = r.CancelHandoff(ctx, run.ID)
	must(t, e)

	lateBody := "late report that must not overwrite cancel or advance cursor"
	svc.finishResult(beforeTask, run.ID, "schedule", chronotime.Now(), executionResult{Report: &lateBody, Attempts: 1})

	gotRun, e := r.GetRun(ctx, run.ID)
	must(t, e)
	if gotRun.Status != "canceled" || gotRun.ReportPath != nil || gotRun.ReportHash != nil {
		t.Fatalf("late finishResult mutated canceled run: %+v", gotRun)
	}
	afterTask, e := r.Get(ctx, task.ID)
	must(t, e)
	if afterTask.LastRunAt != beforeTask.LastRunAt || afterTask.LastStatus == nil || *afterTask.LastStatus != "canceled" {
		t.Fatalf("late finishResult mutated task cursor/status: before=%+v after=%+v", beforeTask, afterTask)
	}
	var orphanFiles []string
	_ = filepath.WalkDir(filepath.Join(opts.DataDir, "scheduled", task.ID), func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			orphanFiles = append(orphanFiles, p)
		}
		return nil
	})
	if len(orphanFiles) != 0 {
		t.Fatalf("expected orphan report cleanup after CAS loss, found files: %v", orphanFiles)
	}
}
