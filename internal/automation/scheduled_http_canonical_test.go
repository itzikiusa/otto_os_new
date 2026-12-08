//go:build darwin && cgo && automation_canonical

package automation

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Root-only Darwin platform fixture. Source report uses fs::canonicalize on
// both paths; canonical case spelling must make an inside-root alias readable.
func TestScheduledHTTPDarwinReportCanonicalCaseAlias(t *testing.T) {
	f := scheduledHTTPSetup(t)
	task := serviceTask(t, f.o.Tasks)
	ctx := context.Background()
	root := filepath.Join(f.o.DataDir, "scheduled")
	must(t, os.MkdirAll(root, 0700))
	file := filepath.Join(root, "MixedCaseReport.md")
	must(t, os.WriteFile(file, []byte("# private canonical report"), 0600))
	alias := strings.ToUpper(file)
	if _, e := os.Stat(alias); e != nil {
		t.Skip("case-alias fixture requires case-insensitive volume")
	}
	run, e := f.o.Tasks.CreateRun(ctx, NewRun{TaskID: task.ID, WorkspaceID: "ws", Trigger: "manual"})
	must(t, e)
	must(t, f.o.Tasks.FinishRun(ctx, run.ID, FinishRun{Status: "ok", ReportRel: &alias}))
	w := f.call(t, "owner", "GET", "/api/v1/scheduled-tasks/runs/"+run.ID+"/report", "")
	scheduledStatus(t, w, 200)
	if w.Body.String() != "# private canonical report" {
		t.Fatal(w.Body.String())
	}
}
