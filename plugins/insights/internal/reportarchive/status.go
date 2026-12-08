package reportarchive

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/itzikiusa/otto-plugin-insights/internal/calendar"
	"github.com/itzikiusa/otto-plugin-insights/internal/rustutf8"
)

type ReportStatus struct {
	Report         *ReportView `json:"report"`
	HTMLRevision   *string     `json:"html_revision"`
	Complete       bool        `json:"complete"`
	CompletedRunID *string     `json:"completed_run_id,omitempty"`
	NoActivity     bool        `json:"no_activity,omitempty"`
}

func (a *Archive) Status(dir, key string, summary bool) (ReportStatus, error) {
	kind, rangeText, ok := strings.Cut(key, ":")
	if !ok {
		return ReportStatus{}, errors.New("invalid report key")
	}
	k, ok := calendar.FromPeriod(kind)
	if !ok {
		return ReportStatus{}, errors.New("invalid report kind")
	}
	row, ok := parseFilename("report-"+k.Word()+"-"+rangeText+".html", k.Word())
	if !ok {
		return ReportStatus{}, errors.New("invalid report period")
	}
	root, err := a.open(dir)
	if err != nil || root == nil {
		return ReportStatus{}, err
	}
	defer root.Close()
	return a.report(root, nil, row, key, summary, true), nil
}

func (a *Archive) report(root, local *os.Root, p period, key string, summary, checkCompletion bool) ReportStatus {
	htmlPath := p.artifact("report", "html")
	summaryPath := p.artifact("summary", "md")
	html := artifactStat(root, local, htmlPath)
	summaryInfo := artifactStat(root, local, summaryPath)
	metrics := artifactStat(root, local, p.artifact("metrics", "json"))
	status := ReportStatus{Complete: html != nil}
	if html != nil {
		value := revision(html)
		status.HTMLRevision = &value
	}
	if checkCompletion {
		allFiles := html != nil && summaryInfo != nil && metrics != nil
		if manifest, ok := readJSON(root, p.artifact("completion", "json")); ok {
			done := string(manifest["complete"]) == "true"
			status.NoActivity = done && string(manifest["no_activity"]) == "true"
			if value := manifest["run_id"]; done && len(value) > 0 && value[0] == '"' {
				var id string
				if json.Unmarshal(value, &id) == nil {
					status.CompletedRunID = &id
				}
			}
			status.Complete = status.NoActivity || (done && allFiles && a.containsIndexKey(root, key))
		} else {
			status.Complete = allFiles && a.containsIndexKey(root, key)
		}
	}
	if html == nil && summaryInfo == nil && metrics == nil {
		return status
	}
	view := ReportView{Kind: p.kind, PeriodStart: dashed(p.start), PeriodEnd: dashed(p.end)}
	var last time.Time
	for _, info := range []fs.FileInfo{html, summaryInfo, metrics} {
		if info != nil && info.ModTime().After(last) {
			last = info.ModTime()
		}
	}
	if !last.IsZero() {
		view.CreatedAt = timestamp(last)
	}
	if html != nil {
		path := filepath.Join(a.dir, htmlPath)
		view.HTMLPath = &path
	}
	if summary {
		view.Summary = a.summary(root, summaryPath, summaryInfo)
	}
	status.Report = &view
	return status
}

func artifactStat(root, local *os.Root, name string) fs.FileInfo {
	if local != nil {
		info, err := local.Stat(filepath.Base(name))
		if err == nil {
			if info.Mode().IsRegular() {
				return info
			}
			return nil
		}
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
	}
	return statFile(root, name)
}

func statFile(root *os.Root, name string) fs.FileInfo {
	info, err := root.Stat(name)
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	return info
}

func readJSON(root *os.Root, name string) (map[string]json.RawMessage, bool) {
	if statFile(root, name) == nil {
		return nil, false
	}
	raw, err := root.ReadFile(name)
	if err != nil || !utf8.Valid(raw) || !json.Valid(raw) {
		return nil, false
	}
	var data map[string]json.RawMessage
	_ = json.Unmarshal(raw, &data)
	return data, true
}

func (a *Archive) containsIndexKey(root *os.Root, key string) bool {
	info := statFile(root, "index.json")
	if info == nil {
		return false
	}
	if a.index != nil && info.Size() == a.index.Size() && info.ModTime().Equal(a.index.ModTime()) {
		return a.indexKeys[key]
	}
	doc, ok := readJSON(root, "index.json")
	if !ok {
		return false
	}
	keys := indexMembership(doc)
	a.index, a.indexKeys = info, keys
	return keys[key]
}

func indexMembership(doc map[string]json.RawMessage) map[string]bool {
	var rows []json.RawMessage
	_ = json.Unmarshal(doc["series"], &rows)
	keys := make(map[string]bool, len(rows))
	for _, row := range rows {
		var item map[string]json.RawMessage
		if json.Unmarshal(row, &item) != nil {
			continue
		}
		if raw := item["period_key"]; len(raw) > 0 && raw[0] == '"' {
			var value string
			if json.Unmarshal(raw, &value) == nil {
				keys[value] = true
			}
		}
	}
	return keys
}

func dashed(value string) string { return value[:4] + "-" + value[4:6] + "-" + value[6:] }

func revision(info fs.FileInfo) string {
	return strconv.FormatInt(info.Size(), 10) + ":" + timestamp(info.ModTime())
}

func timestamp(value time.Time) string {
	value = value.UTC()
	const base = "2006-01-02T15:04:05"
	switch {
	case value.Nanosecond() == 0:
		return value.Format(base + "+00:00")
	case value.Nanosecond()%1_000_000 == 0:
		return value.Format(base + ".000+00:00")
	case value.Nanosecond()%1_000 == 0:
		return value.Format(base + ".000000+00:00")
	default:
		return value.Format(base + ".000000000+00:00")
	}
}

type preview struct{ path, revision, text string }

func (a *Archive) summary(root *os.Root, path string, info fs.FileInfo) string {
	key := ""
	if info != nil {
		key = revision(info)
	}
	for i, item := range a.previews {
		if item.path == path && item.revision == key {
			copy(a.previews[i:], a.previews[i+1:])
			a.previews[len(a.previews)-1] = item
			return item.text
		}
	}
	text := ""
	if info != nil {
		if file, err := root.Open(path); err == nil {
			bytes, _ := io.ReadAll(io.LimitReader(file, 64*1024))
			_ = file.Close()
			text = firstLines(rustutf8.Lossy(bytes))
		}
	}
	kept := a.previews[:0]
	for _, item := range a.previews {
		if item.path != path {
			kept = append(kept, item)
		}
	}
	if len(kept) == 64 {
		kept = kept[1:]
	}
	a.previews = append(kept, preview{path: path, revision: key, text: text})
	return text
}

func firstLines(text string) string {
	lines := make([]string, 0, 80)
	for len(lines) < 80 && text != "" {
		line, rest, newline := strings.Cut(text, "\n")
		if newline {
			line = strings.TrimSuffix(line, "\r")
		}
		lines = append(lines, line)
		text = rest
	}
	return strings.Join(lines, "\n")
}
