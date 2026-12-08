package reportarchive

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	maxScheduleIndex    = 4 * 1024 * 1024
	maxScheduleManifest = 64 * 1024
	maxScheduleAttempts = 3
)

var (
	errScheduleArchive = errors.New("scheduler archive cannot be read safely")
	surrogateEscape    = regexp.MustCompile(`(?i)\\ud[89a-f]`)
)

type ScheduleAdmission struct {
	Key            string `json:"key"`
	Complete       bool   `json:"complete"`
	NoActivity     bool   `json:"no_activity"`
	CatchupAllowed bool   `json:"catchup_allowed"`
}

// ScheduleAdmission reads the three host-selected due periods. Its output is
// a fresh archive snapshot. The host owns retries, admission, and all writes.
func (a *Archive) ScheduleAdmission(dir string, keys []string) ([]ScheduleAdmission, error) {
	if len(keys) != len(kinds) {
		return nil, errors.New("three ordered scheduler cadence keys are required")
	}
	var periods [len(kinds)]period
	for i, kind := range kinds {
		start, end, found := strings.Cut(strings.TrimPrefix(keys[i], kind+":"), "_")
		if !found || !strings.HasPrefix(keys[i], kind+":") || !validDateKey(start) || !validDateKey(end) {
			return nil, errors.New("invalid scheduler cadence key")
		}
		periods[i] = period{kind: kind, start: start, end: end}
	}
	root, err := a.open(dir)
	if err != nil {
		return nil, errScheduleArchive
	}
	result := make([]ScheduleAdmission, len(keys))
	for i, key := range keys {
		result[i] = ScheduleAdmission{Key: key, CatchupAllowed: true}
	}
	if root == nil {
		return result, nil
	}
	defer root.Close()
	_, index, err := readScheduleDocument(root, "index.json", maxScheduleIndex)
	if err != nil {
		return nil, err
	}
	membership := indexMembership(index)
	for i, p := range periods {
		present, manifest, err := readScheduleDocument(root, p.artifact("completion", "json"), maxScheduleManifest)
		if err != nil {
			return nil, err
		}
		final := string(manifest["complete"]) == "true"
		row := &result[i]
		row.NoActivity = final && string(manifest["no_activity"]) == "true"
		var attempts uint64
		_ = json.Unmarshal(manifest["attempt"], &attempts)
		row.CatchupAllowed = !row.NoActivity &&
			(final || (string(manifest["stopped"]) != "true" && attempts < maxScheduleAttempts))
		if membership[row.Key] {
			row.Complete, err = scheduledReportDone(root, p, present, final)
			if err != nil {
				return nil, err
			}
		}
	}
	return result, nil
}

func scheduledReportDone(root *os.Root, p period, manifestPresent, final bool) (bool, error) {
	if manifestPresent && !final {
		return false, nil
	}
	artifacts := []string{p.artifact("report", "html")}
	if manifestPresent {
		artifacts = append(artifacts, p.artifact("summary", "md"), p.artifact("metrics", "json"))
	}
	for _, name := range artifacts {
		info, err := scheduleStat(root, name)
		if err != nil || info == nil || !info.Mode().IsRegular() {
			return false, err
		}
	}
	return true, nil
}

func scheduleStat(root *os.Root, name string) (fs.FileInfo, error) {
	info, err := root.Stat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, errScheduleArchive
	}
	return info, nil
}

func readScheduleDocument(root *os.Root, name string, limit int64) (bool, map[string]json.RawMessage, error) {
	info, err := scheduleStat(root, name)
	if err != nil || info == nil {
		return false, nil, err
	}
	if info.IsDir() {
		return true, nil, nil
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return true, nil, errScheduleArchive
	}
	file, err := root.Open(name)
	if err != nil {
		return true, nil, errScheduleArchive
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !sameDirectory(info, opened) {
		return true, nil, errScheduleArchive
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || int64(len(data)) > limit {
		return true, nil, errScheduleArchive
	}
	after, err := file.Stat()
	if err != nil || !sameDirectory(opened, after) {
		return true, nil, errScheduleArchive
	}
	if !utf8.Valid(data) || !json.Valid(data) {
		return true, nil, nil
	}
	if !scheduleEncodingMatchesHost(data) {
		return true, nil, errScheduleArchive
	}
	var document map[string]json.RawMessage
	_ = json.Unmarshal(data, &document)
	return true, document, nil
}

// Go accepts some encodings which the host's JSON decoder rejects. Delegate
// ambiguous surrogate values, excessively nested data and non-finite numbers.
func scheduleEncodingMatchesHost(data []byte) bool {
	decoder := json.NewDecoder(bytes.NewReader(data))
	mayHaveSurrogate := surrogateEscape.Match(data)
	depth := 0
	for {
		token, err := decoder.Token()
		if err != nil {
			return errors.Is(err, io.EOF)
		}
		switch value := token.(type) {
		case json.Delim:
			switch value {
			case '{', '[':
				depth++
				if depth > 120 {
					return false
				}
			case '}', ']':
				depth--
			}
		case string:
			if mayHaveSurrogate && strings.ContainsRune(value, utf8.RuneError) {
				return false
			}
		}
	}
}
