package insightsarchive

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"otto/internal/chronotime"
	"otto/internal/fsio"
	"otto/internal/transcript"
)

type ReportView struct {
	Kind        string  `json:"kind"`
	PeriodStart string  `json:"period_start"`
	PeriodEnd   string  `json:"period_end"`
	HTMLPath    *string `json:"html_path"`
	Summary     string  `json:"summary"`
	CreatedAt   string  `json:"created_at"`
}
type ReportStatus struct {
	Report       *ReportView `json:"report"`
	HTMLRevision *string     `json:"html_revision"`
}

func strptr(s string) *string { return &s }
func Dashed(s string) string {
	if len(s) == 8 {
		return s[:4] + "-" + s[4:6] + "-" + s[6:]
	}
	return s
}
func Revision(m os.FileInfo) *string {
	if m == nil {
		return nil
	}
	t, e := chronotime.FromTime(m.ModTime())
	if e != nil {
		return strptr(fmt.Sprint(m.Size()) + ":")
	}
	return strptr(fmt.Sprintf("%d:%s", m.Size(), t.RFC3339()))
}
func EqualString(a, b *string) bool { return a == nil && b == nil || a != nil && b != nil && *a == *b }

// SavedReportReader returns a bounded summary preview of a host-selected key.
// The mounted edition determines what to return when a preview is declined.
type SavedReportReader func(ctx context.Context, archiveDir, key string) (ReportStatus, bool)

func ReadSavedReport(ctx context.Context, dir, key string, worker SavedReportReader) (ReportStatus, bool) {
	base, stem, ok := ArtifactStem(dir, key)
	if !ok || ctx.Err() != nil {
		return ReportStatus{}, false
	}
	paths := [...]string{
		dir, base,
		transcript.JoinPath(base, "report-"+stem+".html"),
		transcript.JoinPath(base, "summary-"+stem+".md"),
		transcript.JoinPath(base, "metrics-"+stem+".json"),
		transcript.JoinPath(base, "completion-"+stem+".json"),
		transcript.JoinPath(dir, "index.json"),
	}
	var before [len(paths)]os.FileInfo
	for i, path := range paths {
		info, err := os.Lstat(path)
		switch {
		case i < 2:
			if err != nil || !info.IsDir() {
				return ReportStatus{}, false
			}
		case errors.Is(err, os.ErrNotExist):
			continue
		case err != nil || !info.Mode().IsRegular():
			// The native view still follows archived symlinks and handles
			// irregular saved artifacts with its existing logic.
			return ReportStatus{}, false
		case i >= 5 && info.Size() > 4*1024*1024:
			// The worker may consult completion/index files while projecting
			// status. Limit their input sizes even though they stay private.
			return ReportStatus{}, false
		}
		before[i] = info
	}
	if before[3] == nil {
		return ReportStatus{}, false
	}
	status, ok := worker(ctx, dir, key)
	if !ok || status.Report == nil || ctx.Err() != nil {
		return ReportStatus{}, false
	}
	for i, path := range paths {
		current, err := os.Lstat(path)
		if before[i] == nil && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if before[i] == nil || err != nil || !fsio.SameFileVersion(before[i], current) {
			return ReportStatus{}, false
		}
	}

	// Check the worker projected the exact selected lexical archive path and
	// preserve the host's timestamp formatting for unusual filesystem dates.
	rangeText := stem[len(stem)-17:]
	report := status.Report
	if report.Kind != filepath.Base(base) || report.PeriodStart != Dashed(rangeText[:8]) ||
		report.PeriodEnd != Dashed(rangeText[9:]) || !EqualString(status.HTMLRevision, Revision(before[2])) {
		return ReportStatus{}, false
	}
	var expectedHTML *string
	if before[2] != nil {
		expectedHTML = &paths[2]
	}
	if !EqualString(report.HTMLPath, expectedHTML) {
		return ReportStatus{}, false
	}
	newest := before[3].ModTime()
	for _, info := range []os.FileInfo{before[2], before[4]} {
		if info != nil && info.ModTime().After(newest) {
			newest = info.ModTime()
		}
	}
	stamp, err := chronotime.FromTime(newest)
	if err != nil || report.CreatedAt != stamp.RFC3339() {
		return ReportStatus{}, false
	}
	return status, true
}
