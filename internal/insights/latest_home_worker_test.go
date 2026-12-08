package insights

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestHomeLatestReportsUsesVerifiedProjectionAndLeavesArchiveFallback(t *testing.T) {
	f := newHTTPFixture(t)
	dir := f.s.Directory()
	daily := filepath.Join(dir, "daily")
	weekly := filepath.Join(dir, "weekly")
	const newer = "daily-20261010_20261010"
	const older = "daily-20261009_20261009"
	const week = "weekly-20260926_20261002"
	md := filepath.Join(daily, "summary-"+newer+".md")
	html := filepath.Join(daily, "report-"+newer+".html")
	const summary = "---\ntitle: Latest Home report\n---\nNew daily Markdown"
	put(t, md, summary)
	put(t, html, "<p>saved raw HTML</p>")
	put(t, filepath.Join(daily, "summary-"+older+".md"), "older daily")
	put(t, filepath.Join(weekly, "summary-"+week+".md"), "weekly")
	// The newest monthly period is named by an unsupported sibling alone.
	// Its missing real artifacts suppress that cadence's older report.
	put(t, filepath.Join(dir, "monthly", "report-monthly-20261101_20261130.bak"), "backup only")
	put(t, filepath.Join(dir, "monthly", "summary-monthly-20261001_20261031.md"), "older month")
	const query = "/api/v1/insights/reports?latest=true&summaries=true"

	read := func() []ReportView {
		t.Helper()
		w := f.call("GET", query, "member", "")
		expectStatus(t, w, 200)
		var rows []ReportView
		if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil {
			t.Fatal(err)
		}
		return rows
	}
	native := read()
	if len(native) != 2 || native[0].Kind != "daily" || native[1].Kind != "weekly" || native[0].Summary != summary {
		t.Fatal("native fixture did not exercise the cadence and raw summary rules", native)
	}
	calls := 0
	mode := "take"
	f.h.(*httpHandler).o.ReadLatestReports = func(_ context.Context, root string) ([]ReportView, bool) {
		calls++
		if root != dir {
			t.Fatal("unexpected host archive", root)
		}
		rows := append([]ReportView(nil), native...)
		rows[0].Summary = "causal worker preview"
		switch mode {
		case "decline":
			return nil, false
		case "wrong-period":
			rows[0].PeriodStart = "2026-10-09"
		case "stale":
			put(t, md, "fresh content after worker pickup")
		}
		return rows, true
	}
	expectStatus(t, f.call("GET", query, "", ""), 401)
	expectStatus(t, f.call("GET", query, "denied", ""), 403)
	expectStatus(t, f.call("GET", "/api/v1/insights/reports?limit=1&summaries=true", "member", ""), 200)
	expectStatus(t, f.call("GET", "/api/v1/insights/reports?latest=true&summaries=1", "member", ""), 400)
	if calls != 0 {
		t.Fatal("non-Home or unauthorized request called the latest worker", calls)
	}
	if rows := read(); len(rows) != 2 || rows[0].Summary != "causal worker preview" || calls != 1 {
		t.Fatal("Home read did not consume an attributed projection", calls, rows)
	}
	for _, fallback := range []string{"decline", "wrong-period"} {
		mode = fallback
		if rows := read(); !reflect.DeepEqual(rows, native) {
			t.Fatal("unsafe reply changed native Home view", fallback, rows)
		}
	}
	mode = "stale"
	if rows := read(); len(rows) != 2 || rows[0].Summary != "fresh content after worker pickup" || calls != 4 {
		t.Fatal("archive change didn't reread the native selection", calls, rows)
	}
	if err := os.Remove(md); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(weekly, "shared.md"), summary)
	if err := os.Symlink("../weekly/shared.md", md); err != nil {
		t.Fatal(err)
	}
	if rows := read(); len(rows) != 2 || rows[0].Summary != summary || calls != 4 {
		t.Fatal("archived sibling link no longer used the native preview", calls, rows)
	}
	w := f.call("GET", "/api/v1/insights/report?path="+url.QueryEscape(html), "member", "")
	if w.Code != 200 || w.Body.String() != "<p>saved raw HTML</p>" || calls != 4 {
		t.Fatal("Home report drill-in HTML changed", w.Code, w.Body.String(), calls)
	}
}

func TestHomeLatestReportsAcceptsAttestedEmptyArchive(t *testing.T) {
	f := newHTTPFixture(t)
	calls := 0
	f.h.(*httpHandler).o.ReadLatestReports = func(_ context.Context, root string) ([]ReportView, bool) {
		calls++
		if root != f.s.Directory() {
			t.Fatal("unexpected empty archive", root)
		}
		return []ReportView{}, true
	}
	w := f.call("GET", "/api/v1/insights/reports?latest=true&summaries=true", "member", "")
	expectStatus(t, w, 200)
	if w.Body.String() != "[]" || calls != 1 {
		t.Fatal("empty worker projection", w.Body.String(), calls)
	}
}
