package reportarchive

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestReportPaginationLatestAndRefresh(t *testing.T) {
	dir := t.TempDir()
	writeFixture(t, dir, "daily/report-daily-20261130_20261130.html", "daily")
	writeFixture(t, dir, "weekly/summary-weekly-20261124_20261130.md", "first\r\nsecond\n")
	writeFixture(t, dir, "monthly/metrics-monthly-20261101_20261130.json", "{}")
	writeFixture(t, dir, "daily/summary-daily-20261129_20261129.md", "previous")
	writeFixture(t, dir, "daily/report-daily-bad.html", "ignore")
	var archive Archive
	offset, limit := uint64(1), uint64(2)
	rows, err := archive.Reports(dir, ReportsQuery{Offset: &offset, Limit: &limit, Summaries: true})
	if err != nil || len(rows) != 2 || rows[0].Kind != "weekly" || rows[0].Summary != "first\nsecond" || rows[1].Kind != "monthly" {
		t.Fatalf("unexpected sorted page: %+v, %v", rows, err)
	}
	latest, err := archive.Reports(dir, ReportsQuery{Offset: &offset, Limit: &limit, Latest: true})
	if err != nil || len(latest) != 3 || !reflect.DeepEqual([]string{latest[0].Kind, latest[1].Kind, latest[2].Kind}, []string{"daily", "weekly", "monthly"}) {
		t.Fatalf("unexpected latest page: %+v, %v", latest, err)
	}
	writeFixture(t, dir, "weekly/report-weekly-20261201_20261207.html", "next week")
	latest, err = archive.Reports(dir, ReportsQuery{Latest: true})
	if err != nil || len(latest) != 3 || latest[0].PeriodEnd != "2026-12-07" || latest[0].Summary != "" {
		t.Fatalf("archive did not reconcile new file: %+v, %v", latest, err)
	}
}

func TestReportStatusPreservesPublicationQuirks(t *testing.T) {
	dir := t.TempDir()
	const key = "daily:20261130_20261130"
	const stem = "daily-20261130_20261130"
	var archive Archive
	writeFixture(t, dir, "daily/summary-"+stem+".md", strings.Repeat("line\r\n", 81)+"tail")
	status, err := archive.Status(dir, key, true)
	if err != nil || status.Complete || status.Report == nil || status.Report.HTMLPath != nil || strings.Count(status.Report.Summary, "\n") != 79 {
		t.Fatalf("expected bounded summary-only draft: %+v, %v", status, err)
	}
	writeFixture(t, dir, "daily/report-"+stem+".html", "<html>")
	writeFixture(t, dir, "daily/metrics-"+stem+".json", "{}")
	writeFixture(t, dir, "index.json", `{"series":[null,42,{"PERIOD_KEY":"`+key+`"}]}`)
	status, err = archive.Status(dir, key, false)
	if err != nil || status.Complete {
		t.Fatalf("index membership accepted a differently cased field: %+v, %v", status, err)
	}
	writeFixture(t, dir, "index.json", `{"series":[{"period_key":"`+key+`"}]}`)
	status, err = archive.Status(dir, key, false)
	if err != nil || !status.Complete || status.HTMLRevision == nil || *status.HTMLRevision != "6:2026-12-01T00:00:00+00:00" || status.CompletedRunID != nil {
		t.Fatalf("legacy complete status: %+v, %v", status, err)
	}
	writeFixture(t, dir, "daily/completion-"+stem+".json", `{"complete":true,"run_id":"fixture-run"}`)
	status, err = archive.Status(dir, key, false)
	if err != nil || !status.Complete || status.CompletedRunID == nil || *status.CompletedRunID != "fixture-run" {
		t.Fatalf("published completion: %+v, %v", status, err)
	}
	// Native membership compares the original key, including a cadence alias.
	status, err = archive.Status(dir, "day:20261130_20261130", false)
	if err != nil || status.Complete || status.Report == nil {
		t.Fatalf("alias report view changed membership: %+v, %v", status, err)
	}
	writeFixture(t, dir, "weekly/completion-weekly-20261123_20261129.json", `{"complete":true,"no_activity":true,"run_id":"empty-run"}`)
	status, err = archive.Status(dir, "weekly:20261123_20261129", false)
	if err != nil || !status.Complete || !status.NoActivity || status.Report != nil {
		t.Fatalf("empty terminal state: %+v, %v", status, err)
	}
}

func writeFixture(t *testing.T, root, rel, content string) {
	t.Helper()
	path := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	stamp := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
}

func TestPreviewBoundsAndConfinesArtifactReads(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	const stem = "daily-20261201_20261201"
	writeFixture(t, outside, "secret.md", "outside synthetic content")
	writeFixture(t, dir, "daily/report-"+stem+".html", "published")
	if err := os.Symlink(filepath.Join(outside, "secret.md"), filepath.Join(dir, "daily", "summary-"+stem+".md")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	var archive Archive
	status, err := archive.Status(dir, "daily:20261201_20261201", true)
	if err != nil || status.Report == nil || status.Report.Summary != "" {
		t.Fatalf("archive read content outside the authorized root: %+v, %v", status, err)
	}
	const next = "daily-20261202_20261202"
	writeFixture(t, dir, "daily/summary-"+next+".md", strings.Repeat("x", 65534)+"\xe2\x82\xac"+"tail")
	status, err = archive.Status(dir, "daily:20261202_20261202", true)
	if err != nil || status.Report == nil || status.Report.Summary != strings.Repeat("x", 65534)+"\ufffd" {
		t.Fatalf("preview did not truncate with Rust UTF-8 behavior, error = %v", err)
	}
}

func TestReportListFollowsLinksWithinArchive(t *testing.T) {
	dir := t.TempDir()
	writeFixture(t, dir, "daily/report-daily-20261202_20261202.html", "published")
	writeFixture(t, dir, "weekly/summary-shared.md", "inside archive")
	if err := os.Symlink("../weekly/summary-shared.md", filepath.Join(dir, "daily", "summary-daily-20261202_20261202.md")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	var archive Archive
	rows, err := archive.Reports(dir, ReportsQuery{Summaries: true})
	if err != nil || len(rows) != 1 || rows[0].Summary != "inside archive" {
		t.Fatalf("archive lost permitted cross-cadence link: %+v, %v", rows, err)
	}
}
