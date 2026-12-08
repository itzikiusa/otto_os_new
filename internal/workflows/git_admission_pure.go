package workflows

import (
	"encoding/json"
	"otto/internal/orderedjson"
	"strings"
	"unicode"
)

// SeedInputFromEntries preserves explicit nonblank run facts while giving Git
// aware nodes the normalized successful references. The original declarations
// remain in repos.json; the persisted original run input is not rewritten.
func SeedInputFromEntries(input json.RawMessage, entries []RepoEntry) json.RawMessage {
	valid := []RepoEntry{}
	for _, entry := range entries {
		if entry.Error == nil {
			valid = append(valid, entry)
		}
	}
	if len(valid) == 0 {
		return cloneRaw(input)
	}
	m := objectValue(input)
	if m == nil {
		m = orderedjson.New()
		if string(input) != "null" && len(input) > 0 {
			v, _ := orderedjson.Decode(input)
			m.Set("input", v)
		}
	}
	missing := func(k string) bool {
		v, ok := m.Get(k)
		if !ok {
			return true
		}
		s, ok := v.(string)
		return !ok || strings.TrimSpace(s) == ""
	}
	for _, key := range []string{"working_directory", "base", "repo_id"} {
		if !missing(key) {
			continue
		}
		for _, entry := range valid {
			var value *string
			switch key {
			case "working_directory":
				value = entry.Worktree
			case "base":
				value = entry.Base
			case "repo_id":
				value = entry.RepoID
			}
			if value != nil {
				m.Set(key, *value)
				break
			}
		}
	}
	targets := []json.RawMessage{}
	for _, entry := range valid {
		targets = append(targets, EntryToTarget(entry))
	}
	m.Set("repos", targets)
	return encodeRaw(m)
}
func FetchableWorkflowBranch(base string) bool {
	if base == "" || strings.HasPrefix(base, "-") || strings.HasPrefix(base, "/") || strings.Contains(base, "..") {
		return false
	}
	for _, r := range base {
		if unicode.IsSpace(r) || unicode.IsControl(r) || strings.ContainsRune(":^~?*[\\+", r) {
			return false
		}
	}
	return true
}
