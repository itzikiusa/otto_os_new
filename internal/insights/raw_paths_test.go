package insights

import (
	"os"
	"otto/internal/chronotime"
	"path/filepath"
	"strings"
	"testing"
)

func TestRawPathsKeepPhysicalArtifactAndCollectorStores(t *testing.T) {
	root := t.TempDir()
	physical := filepath.Join(root, "physical")
	if e := os.MkdirAll(filepath.Join(physical, "deep"), 0700); e != nil {
		t.Fatal(e)
	}
	alias := filepath.Join(root, "alias")
	if e := os.Symlink(filepath.Join(physical, "deep"), alias); e != nil {
		t.Fatal(e)
	}
	dir := alias + "/../insights"
	physicalDir := filepath.Join(physical, "insights")
	if e := os.MkdirAll(physicalDir, 0700); e != nil {
		t.Fatal(e)
	}
	put(t, filepath.Join(physicalDir, "config.json"), `{"daily":true}`)
	if !ReadConfig(dir).Daily {
		t.Error("config read selected lexical sibling")
	}
	attempt := ScheduleAttempt{Period: "daily:20261010_20261010", Attempts: 1, At: chronotime.Now()}
	writeScheduleStatus(dir, "daily", &attempt)
	if got := ReadScheduleStatus(physicalDir); got["daily"].Attempts != 1 {
		t.Errorf("schedule state escaped physical profile: %v", got)
	}
	key := "daily:20261010_20261010"
	stem := "daily-20261010_20261010"
	for name, body := range map[string]string{
		"index.json":                         `{"series":[{"period_key":"daily:20261010_20261010"}]}`,
		"daily/report-" + stem + ".html":     "report",
		"daily/summary-" + stem + ".md":      "summary",
		"daily/metrics-" + stem + ".json":    "{}",
		"daily/completion-" + stem + ".json": `{"run_id":"raw-run","complete":true}`,
	} {
		put(t, filepath.Join(physicalDir, name), body)
	}
	if !PeriodDone(dir, Day, date(2026, 10, 10), date(2026, 10, 10)) || !runCompleted(dir, run("raw-run", key)) {
		t.Error("completion ignored physical artifacts")
	}
	a := reportArchive{}
	status, e := a.status(dir, key, true)
	if e != nil || status.Report == nil || status.Report.Summary != "summary" {
		t.Errorf("report status: %+v %v", status, e)
	} else if status.Report.HTMLPath == nil || !strings.HasPrefix(*status.Report.HTMLPath, dir+"/") {
		t.Error("report path spelling cleaned")
	}
	if rows := a.page(dir, ReportsQuery{}); len(rows) != 1 {
		t.Errorf("archive selected lexical sibling: %d rows", len(rows))
	}
	if got := recoveryMode(dir, key, Scheduled); got != Recovery {
		t.Error("recovery ignored physical artifacts")
	}
	collector, e := materializeCollector(dir)
	if e != nil {
		t.Fatal(e)
	}
	if !strings.HasPrefix(collector, dir+"/collectors/") {
		t.Error("collector path spelling cleaned")
	}
	if _, e = os.Stat(filepath.Join(physicalDir, "collectors", filepath.Base(collector))); e != nil {
		t.Error("collector escaped physical profile", e)
	}
	manifest := dir + "/daily/completion-" + stem + ".json"
	if e = markStopped(manifest, "raw-run"); e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(filepath.Join(root, "insights")); !os.IsNotExist(e) {
		t.Fatalf("lexical sibling created: %v", e)
	}
}
