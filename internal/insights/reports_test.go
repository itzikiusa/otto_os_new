package insights

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSourceStatusIOConstantFor300And1000ReportsAndRequiresNewHTML(t *testing.T) {
	d := t.TempDir()
	a := reportArchive{}
	first := date(2020, 1, 1)
	for i := 0; i < 1000; i++ {
		day := first.AddDate(0, 0, i).Format("20060102")
		for _, f := range []struct{ prefix, ext string }{{"report", "html"}, {"summary", "md"}, {"metrics", "json"}} {
			put(t, filepath.Join(d, "daily", f.prefix+"-daily-"+day+"_"+day+"."+f.ext), "one")
		}
		if i == 299 || i == 999 {
			a.stats, a.reads = 0, 0
			for j := 0; j < 10; j++ {
				if _, e := a.status(d, "daily:20200101_20200101", false); e != nil {
					t.Fatal(e)
				}
			}
			if a.stats != 30 || a.reads != 0 {
				t.Fatal(a.stats, a.reads)
			}
		}
	}
	key := "daily:20200101_20200101"
	before, _ := a.status(d, key, false)
	put(t, filepath.Join(d, "daily/summary-daily-20200101_20200101.md"), "new summary first")
	after, _ := a.status(d, key, true)
	if !equalString(before.HTMLRevision, after.HTMLRevision) {
		t.Fatal("summary completed HTML")
	}
	put(t, filepath.Join(d, "daily/report-daily-20200101_20200101.html"), "new html completed")
	after, _ = a.status(d, key, false)
	if equalString(before.HTMLRevision, after.HTMLRevision) {
		t.Fatal("HTML revision unchanged")
	}
	a.stats, a.reads = 0, 0
	limit := uint64(20)
	p := a.page(d, ReportsQuery{Limit: &limit})
	if len(p) != 20 {
		t.Fatal(len(p))
	}
	for _, r := range p {
		if r.Summary != "" {
			t.Fatal(r.Summary)
		}
	}
	if a.stats != 60 || a.reads != 0 {
		t.Fatal(a.stats, a.reads)
	}
	a.stats, a.reads = 0, 0
	p = a.page(d, ReportsQuery{Latest: true, Summaries: true})
	if len(p) != 1 || a.stats != 3 {
		t.Fatal(len(p), a.stats)
	}
}
func TestSourcePreviewsBoundedCachedAndRefreshAfterExternalEdit(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "daily/summary-daily-20200101_20200101.md")
	put(t, p, strings.Repeat("x", 1024*1024))
	a := reportArchive{}
	s, e := a.status(d, "daily:20200101_20200101", true)
	if e != nil || len(s.Report.Summary) > 65536 {
		t.Fatal(s, e)
	}
	a.status(d, "daily:20200101_20200101", true)
	if a.stats != 6 || a.reads != 1 {
		t.Fatal(a.stats, a.reads)
	}
	if e := os.WriteFile(p, []byte("external change"), 0600); e != nil {
		t.Fatal(e)
	}
	s, e = a.status(d, "daily:20200101_20200101", true)
	if e != nil || s.Report.Summary != "external change" {
		t.Fatal(s, e)
	}
	if _, e = a.status(d, "daily:../../outside", false); e == nil {
		t.Fatal("traversal accepted")
	}
}

func TestPreviewSourceLinesRetainUnterminatedCR(t *testing.T) {
	for _, tc := range []struct{ in, want string }{{"a\r\nb\r", "a\nb\r"}, {"\r", "\r"}, {"a\r\n", "a"}, {"", ""}} {
		if got := truncateLines(tc.in, 80); got != tc.want {
			t.Fatalf("source lines %q got%q want%q", tc.in, got, tc.want)
		}
	}
}
