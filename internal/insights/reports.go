package insights

import (
	"io"
	"os"
	"otto/internal/chronotime"
	"otto/internal/insightsarchive"
	"otto/internal/rustutf8"
	"otto/internal/transcript"
	"sort"
	"strings"
	"sync"
)

type ReportView = insightsarchive.ReportView
type ReportsQuery struct {
	Offset    *uint64
	Limit     *uint64
	Summaries bool
	Latest    bool
}
type ReportStatus = insightsarchive.ReportStatus
type preview struct {
	path     string
	revision *string
	text     string
}
type reportArchive struct {
	mu           sync.Mutex
	cache        []preview
	stats, reads uint64
}

var archive reportArchive

func strptr(s string) *string { return &s }
func parsePeriodFromFilename(name, word string) (string, string, bool) {
	return insightsarchive.ParsePeriodFromFilename(name, word)
}
func artifactStem(dir, key string) (string, string, bool) {
	return insightsarchive.ArtifactStem(dir, key)
}
func dashed(s string) string { return insightsarchive.Dashed(s) }
func (a *reportArchive) metadata(path string) os.FileInfo {
	a.mu.Lock()
	a.stats++
	a.mu.Unlock()
	info, e := os.Stat(path)
	if e != nil || !info.Mode().IsRegular() {
		return nil
	}
	return info
}
func revision(info os.FileInfo) *string { return insightsarchive.Revision(info) }
func equalString(a, b *string) bool     { return insightsarchive.EqualString(a, b) }
func truncateLines(s string, n int) string {
	parts := strings.Split(s, "\n")
	lastUnterminated := len(parts) - 1
	if len(parts) > 0 && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	for i := range parts {
		if i < lastUnterminated {
			parts[i] = strings.TrimSuffix(parts[i], "\r")
		}
	}
	if len(parts) > n {
		parts = parts[:n]
	}
	return strings.Join(parts, "\n")
}
func (a *reportArchive) summary(path string, r *string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	for i, e := range a.cache {
		if e.path == path && equalString(e.revision, r) {
			a.cache = append(append(a.cache[:i], a.cache[i+1:]...), e)
			return e.text
		}
	}
	a.reads++
	var raw []byte
	if f, e := os.Open(path); e == nil {
		raw, _ = io.ReadAll(io.LimitReader(f, 64*1024))
		f.Close()
	}
	text := truncateLines(rustutf8.Lossy(raw), 80)
	out := a.cache[:0]
	for _, e := range a.cache {
		if e.path != path {
			out = append(out, e)
		}
	}
	a.cache = append(out, preview{path, r, text})
	if len(a.cache) > 64 {
		a.cache = a.cache[len(a.cache)-64:]
	}
	return text
}
func (a *reportArchive) status(dir, key string, summary bool) (ReportStatus, error) {
	kind, start, end, err := insightsarchive.ParseKey(key)
	if err != nil {
		return ReportStatus{}, err
	}

	stem := kind.Word() + "-" + start + "_" + end
	base := transcript.JoinPath(dir, kind.Word())
	html := transcript.JoinPath(base, "report-"+stem+".html")
	summaryPath := transcript.JoinPath(base, "summary-"+stem+".md")
	meta := []os.FileInfo{a.metadata(html), a.metadata(summaryPath), a.metadata(transcript.JoinPath(base, "metrics-"+stem+".json"))}
	status := ReportStatus{HTMLRevision: revision(meta[0])}
	if meta[0] == nil && meta[1] == nil && meta[2] == nil {
		return status, nil
	}
	view := ReportView{Kind: kind.Word(), PeriodStart: dashed(start), PeriodEnd: dashed(end)}
	if meta[0] != nil {
		view.HTMLPath = strptr(html)
	}
	var newest os.FileInfo
	for _, m := range meta {
		if m != nil && (newest == nil || m.ModTime().After(newest.ModTime())) {
			newest = m
		}
	}
	if newest != nil {
		if t, e := chronotime.FromTime(newest.ModTime()); e == nil {
			view.CreatedAt = t.RFC3339()
		}
	}
	if summary {
		view.Summary = a.summary(summaryPath, revision(meta[1]))
	}
	status.Report = &view
	return status, nil
}
func ReportStatusAt(dir, key string, summary bool) (ReportStatus, error) {
	return archive.status(dir, key, summary)
}
func ListReports(dir string) []ReportView                { return reportPage(dir, ReportsQuery{Summaries: true}) }
func reportPage(dir string, q ReportsQuery) []ReportView { return archive.page(dir, q) }
func (a *reportArchive) page(dir string, q ReportsQuery) []ReportView {
	type period struct{ end, start, kind string }
	set := map[period]bool{}
	for _, k := range allKinds {
		entries, e := os.ReadDir(transcript.JoinPath(dir, k.Word()))
		if e != nil {
			continue
		}
		for _, entry := range entries {
			if s, e, ok := parsePeriodFromFilename(rustutf8.Lossy([]byte(entry.Name())), k.Word()); ok {
				set[period{e, s, k.Word()}] = true
			}
		}
	}
	keys := make([]period, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		x, y := keys[i], keys[j]
		if x.end != y.end {
			return x.end > y.end
		}
		if x.start != y.start {
			return x.start > y.start
		}
		return x.kind > y.kind
	})
	limit := uint64(200)
	if q.Limit != nil {
		limit = max(1, min(200, *q.Limit))
	}
	offset := uint64(0)
	if q.Offset != nil {
		offset = *q.Offset
	}
	if q.Latest {
		offset = 0
		limit = 3
	}
	seen := map[string]bool{}
	out := []ReportView{}
	taken := uint64(0)
	for _, k := range keys {
		if q.Latest {
			if seen[k.kind] {
				continue
			}
			seen[k.kind] = true
		}
		if offset > 0 {
			offset--
			continue
		}
		if taken >= limit {
			break
		}
		taken++
		status, e := a.status(dir, k.kind+":"+k.start+"_"+k.end, q.Summaries)
		if e == nil && status.Report != nil {
			out = append(out, *status.Report)
		}
	}
	return out
}
