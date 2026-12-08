package insightsarchive

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"

	"otto/internal/chronotime"
	"otto/internal/fsio"
	"otto/internal/rustutf8"
)

// LatestReportsReader returns the worker projection for the newest saved report in each cadence.
type LatestReportsReader func(context.Context, string) ([]ReportView, bool)

const maxHomeCadenceEntries = 4096

type latestArchiveStamp struct {
	path string
	info os.FileInfo
	dir  bool
}

func (s *latestArchiveStamp) observe() bool {
	info, err := os.Lstat(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	if err != nil || (s.dir && !info.IsDir()) || (!s.dir && !info.Mode().IsRegular()) {
		return false
	}
	s.info = info
	return true
}

func (s latestArchiveStamp) unchanged() bool {
	info, err := os.Lstat(s.path)
	if s.info == nil {
		return errors.Is(err, os.ErrNotExist)
	}
	return err == nil && fsio.SameFileVersion(s.info, info)
}

// ReadLatestReports verifies report identity and archive stability around a worker read.
func ReadLatestReports(ctx context.Context, dir string, worker LatestReportsReader) ([]ReportView, bool) {
	if worker == nil || ctx.Err() != nil || !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return nil, false
	}
	root := latestArchiveStamp{path: dir, dir: true}
	if !root.observe() {
		return nil, false
	}
	stamps := []latestArchiveStamp{root}
	kinds := [...]Kind{Day, Week, Month}
	expected := make([]ReportView, 0, len(kinds))
	for _, kind := range kinds {
		word := kind.Word()
		cadence := latestArchiveStamp{path: filepath.Join(dir, word), dir: true}
		if !cadence.observe() {
			return nil, false
		}
		stamps = append(stamps, cadence)
		if cadence.info == nil {
			continue
		}
		start, end, ok := newestHomePeriod(cadence.path, word)
		if !ok {
			return nil, false
		}
		if end == "" {
			continue
		}
		// Listing chooses the newest period before it stats the expected
		// siblings. A backup-only newest period can intentionally hide older ones.
		key := word + "-" + start + "_" + end
		view := ReportView{Kind: word, PeriodStart: Dashed(start), PeriodEnd: Dashed(end)}
		var newest os.FileInfo
		for i, file := range []string{"report-" + key + ".html", "summary-" + key + ".md", "metrics-" + key + ".json"} {
			stamp := latestArchiveStamp{path: filepath.Join(cadence.path, file)}
			if !stamp.observe() {
				return nil, false
			}
			stamps = append(stamps, stamp)
			if stamp.info == nil {
				continue
			}
			if newest == nil || stamp.info.ModTime().After(newest.ModTime()) {
				newest = stamp.info
			}
			if i == 0 {
				view.HTMLPath = strptr(stamp.path)
			}
		}
		if newest != nil {
			if at, err := chronotime.FromTime(newest.ModTime()); err == nil {
				view.CreatedAt = at.RFC3339()
			}
			expected = append(expected, view)
		}
	}
	sort.Slice(expected, func(i, j int) bool {
		a, b := expected[i], expected[j]
		if a.PeriodEnd != b.PeriodEnd {
			return a.PeriodEnd > b.PeriodEnd
		}
		if a.PeriodStart != b.PeriodStart {
			return a.PeriodStart > b.PeriodStart
		}
		return a.Kind > b.Kind
	})
	rows, ok := worker(ctx, dir)
	if !ok || ctx.Err() != nil || rows == nil || len(rows) != len(expected) {
		return nil, false
	}
	for i, row := range rows {
		want := expected[i]
		if row.Kind != want.Kind || row.PeriodStart != want.PeriodStart || row.PeriodEnd != want.PeriodEnd ||
			row.CreatedAt != want.CreatedAt || !EqualString(row.HTMLPath, want.HTMLPath) {
			return nil, false
		}
	}
	for _, stamp := range stamps {
		if !stamp.unchanged() {
			return nil, false
		}
	}
	return rows, true
}

func newestHomePeriod(dir, word string) (string, string, bool) {
	file, err := os.Open(dir)
	if err != nil {
		return "", "", false
	}
	defer file.Close()
	entries, err := file.ReadDir(maxHomeCadenceEntries + 1)
	if (err != nil && !errors.Is(err, io.EOF)) || len(entries) > maxHomeCadenceEntries {
		return "", "", false
	}
	var start, end string
	for _, entry := range entries {
		s, e, ok := ParsePeriodFromFilename(rustutf8.Lossy([]byte(entry.Name())), word)
		if ok && (e > end || (e == end && s > start)) {
			start, end = s, e
		}
	}
	return start, end, true
}
