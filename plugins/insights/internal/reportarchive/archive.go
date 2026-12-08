// Package reportarchive reads host-authorized Insights report artifacts.
package reportarchive

import (
	"cmp"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

var kinds = [...]string{"daily", "weekly", "monthly"}

// Archive keeps one daemon's reconciled directories, summary previews and index.
// The private worker processes one request at a time.
type Archive struct {
	dir         string
	directories [3]fs.FileInfo
	byKind      [3][]period
	latest      []period
	all         []period
	previews    []preview
	index       fs.FileInfo
	indexKeys   map[string]bool
}

type ReportsQuery struct {
	Offset    *uint64 `json:"offset,omitempty"`
	Limit     *uint64 `json:"limit,omitempty"`
	Summaries bool    `json:"summaries"`
	Latest    bool    `json:"latest"`
}

type ReportView struct {
	Kind        string  `json:"kind"`
	PeriodStart string  `json:"period_start"`
	PeriodEnd   string  `json:"period_end"`
	HTMLPath    *string `json:"html_path"`
	Summary     string  `json:"summary"`
	CreatedAt   string  `json:"created_at"`
}

type period struct{ kind, start, end string }

func (p period) artifact(prefix, ext string) string {
	return filepath.Join(p.kind, prefix+"-"+p.kind+"-"+p.start+"_"+p.end+"."+ext)
}

func (a *Archive) open(dir string) (*os.Root, error) {
	if !filepath.IsAbs(dir) {
		return nil, errors.New("an absolute Insights directory is required")
	}
	if a.dir != dir {
		*a = Archive{dir: dir}
	}
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return root, err
}

func (a *Archive) Reports(dir string, q ReportsQuery) ([]ReportView, error) {
	out := []ReportView{}
	root, err := a.open(dir)
	if err != nil || root == nil {
		return out, err
	}
	defer root.Close()
	a.reconcile(root)
	rows := a.latest
	if !q.Latest {
		var offset uint64
		limit := uint64(200)
		if q.Offset != nil {
			offset = *q.Offset
		}
		if q.Limit != nil {
			limit = max(1, min(*q.Limit, 200))
		}
		length := uint64(len(a.all))
		start := min(offset, length)
		end := start + min(limit, length-start)
		rows = a.all[start:end]
	}
	// Reuse each cadence directory descriptor across the page's metadata reads.
	// The outer archive remains the authority for links across cadence directories.
	opened := make(map[string]*os.Root, len(kinds))
	for _, row := range rows {
		local, known := opened[row.kind]
		if !known {
			local, _ = root.OpenRoot(row.kind)
			opened[row.kind] = local
			if local != nil {
				defer local.Close()
			}
		}
		status := a.report(root, local, row, "", q.Summaries, false)
		if status.Report != nil {
			out = append(out, *status.Report)
		}
	}
	return out, nil
}

func (a *Archive) reconcile(root *os.Root) {
	changed := false
	for slot, kind := range kinds {
		info, _ := root.Stat(kind)
		if sameDirectory(info, a.directories[slot]) {
			continue
		}
		changed = true
		a.directories[slot] = info
		a.byKind[slot] = scanKind(root, kind)
	}
	if !changed {
		return
	}
	a.latest, a.all = a.latest[:0], a.all[:0]
	for _, rows := range a.byKind {
		if len(rows) > 0 {
			a.latest = append(a.latest, rows[0])
			a.all = append(a.all, rows...)
		}
	}
	slices.SortFunc(a.latest, descendingPeriod)
	slices.SortFunc(a.all, descendingPeriod)
}

func scanKind(root *os.Root, kind string) []period {
	dir, err := root.Open(kind)
	if err != nil {
		return nil
	}
	defer dir.Close()
	entries, _ := dir.ReadDir(-1)
	seen := make(map[period]bool)
	for _, entry := range entries {
		if row, ok := parseFilename(entry.Name(), kind); ok {
			seen[row] = true
		}
	}
	rows := make([]period, 0, len(seen))
	for row := range seen {
		rows = append(rows, row)
	}
	slices.SortFunc(rows, descendingPeriod)
	return rows
}

func descendingPeriod(a, b period) int {
	return cmp.Or(cmp.Compare(b.end, a.end), cmp.Compare(b.start, a.start), cmp.Compare(b.kind, a.kind))
}

func sameDirectory(a, b fs.FileInfo) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return os.SameFile(a, b) && a.ModTime().Equal(b.ModTime()) && a.Size() == b.Size() && sameChangeTime(a, b)
}

func parseFilename(name, kind string) (period, bool) {
	for _, prefix := range []string{"report-", "summary-", "metrics-"} {
		if stem, ok := strings.CutPrefix(name, prefix); ok {
			if dot := strings.LastIndexByte(stem, '.'); dot >= 0 {
				stem = stem[:dot]
			}
			if rangeText, ok := strings.CutPrefix(stem, kind+"-"); ok {
				start, end, _ := strings.Cut(rangeText, "_")
				if validDateKey(start) && validDateKey(end) {
					return period{kind: kind, start: start, end: end}, true
				}
			}
			return period{}, false
		}
	}
	return period{}, false
}

func validDateKey(value string) bool {
	if len(value) != 8 {
		return false
	}
	for i := range len(value) {
		if value[i] < '0' || value[i] > '9' {
			return false
		}
	}
	return true
}
