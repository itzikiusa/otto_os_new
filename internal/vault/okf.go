package vault

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"otto/internal/chronotime"
	"sort"
	"strings"
)

func valueMember(raw json.RawMessage, key string) json.RawMessage {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return nil
	}
	return m[key]
}
func valueString(raw json.RawMessage) string { var s string; _ = json.Unmarshal(raw, &s); return s }
func nonemptyValue(raw json.RawMessage) bool { return strings.TrimSpace(valueString(raw)) != "" }
func datetimeValue(raw json.RawMessage) bool {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return false
	}
	_, e := chronotime.ParseRFC3339(s)
	return e == nil
}
func optionalMetadataWarnings(fm json.RawMessage) []string {
	out := []string{}
	if g := valueMember(fm, "generated"); g != nil {
		if !nonemptyValue(valueMember(g, "by")) || !datetimeValue(valueMember(g, "at")) {
			out = append(out, "`generated` should carry nonempty `by` and an offset-bearing ISO datetime `at`")
		}
	}
	if v := valueMember(fm, "verified"); v != nil {
		good := true
		events := []json.RawMessage{}
		v = bytes.TrimSpace(v)
		if len(v) > 0 && v[0] == '[' {
			if json.Unmarshal(v, &events) != nil {
				good = false
			}
		} else if len(v) > 0 && v[0] == '{' {
			events = append(events, v)
		} else {
			good = false
		}
		for _, event := range events {
			if !nonemptyValue(valueMember(event, "by")) || !datetimeValue(valueMember(event, "at")) {
				good = false
			}
		}
		if !good {
			out = append(out, "`verified` should be a {by, at} mapping or list of verification mappings")
		}
	}
	if v := valueMember(fm, "sources"); v != nil {
		good := true
		var items []json.RawMessage
		v = bytes.TrimSpace(v)
		if len(v) == 0 || v[0] != '[' || json.Unmarshal(v, &items) != nil {
			good = false
		}
		for _, item := range items {
			if !nonemptyValue(valueMember(item, "resource")) {
				good = false
			}
		}
		if !good {
			out = append(out, "`sources` should be a list of mappings with a nonempty `resource` (path, URI or scope descriptor)")
		}
	}
	if v := valueMember(fm, "status"); v != nil {
		switch valueString(v) {
		case "draft", "stable", "deprecated":
		default:
			out = append(out, "recommended lifecycle `status` values are draft, stable or deprecated")
		}
	}
	if v := valueMember(fm, "stale_after"); v != nil && !datetimeValue(v) {
		out = append(out, "`stale_after` should be an absolute ISO datetime with a UTC offset")
	}
	return out
}
func isISODate(s string) bool {
	if len(s) != 10 || s[4] != '-' || s[7] != '-' {
		return false
	}
	for i, c := range []byte(s) {
		if i != 4 && i != 7 && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}
func (e *Engine) OKFValidate(ctx context.Context, ws string, id int64) (OkfReport, error) {
	done, err := e.admit()
	if err != nil {
		return OkfReport{}, err
	}
	defer done()
	if _, err = e.getScoped(ctx, ws, id); err != nil {
		return OkfReport{}, err
	}
	e.EnsureFresh(id)
	rows, err := e.store.OKFRows(ctx, id)
	if err != nil {
		return OkfReport{}, err
	}
	out := OkfReport{Errors: []OkfFinding{}, Warnings: []OkfFinding{}, CheckedNotes: int64(len(rows))}
	notes, indexes := map[string]bool{}, map[string]bool{}
	fail := func(rule, path, message string) {
		out.Errors = append(out.Errors, OkfFinding{Rule: rule, Path: path, Message: message})
	}
	warn := func(rule, path, message string) {
		out.Warnings = append(out.Warnings, OkfFinding{Rule: rule, Path: path, Message: message})
	}
	for _, r := range rows {
		dir := parentDir(r.Path)
		fm, parseErr := jsonValue([]byte(r.FrontmatterJSON))
		if parseErr != nil {
			fm = json.RawMessage("null")
		}
		base := asciiLower(basename(r.Path))
		if r.Reserved {
			if base == "index.md" {
				indexes[dir] = true
				if r.HasFrontmatter {
					root := !strings.Contains(r.Path, "/")
					only := true
					var fields map[string]json.RawMessage
					if json.Unmarshal(fm, &fields) != nil || fields == nil {
						only = false
					}
					for k := range fields {
						if k != "okf_version" {
							only = false
						}
					}
					if !root || !only || r.ParseError {
						msg := "index.md must not have frontmatter"
						if root {
							msg = "root index.md frontmatter may only carry okf_version"
						}
						fail("E3", r.Path, msg)
					}
				}
			} else {
				if r.HasFrontmatter {
					fail("E3", r.Path, "log.md must not have frontmatter")
				}
				for _, h := range headingsJSON(r.HeadingsJSON) {
					if h.Level == 2 && !isISODate(strings.TrimSpace(h.Text)) {
						warn("W5", r.Path, "log heading `## "+strings.TrimSpace(h.Text)+"` is not an ISO date (YYYY-MM-DD)")
					}
				}
			}
			continue
		}
		notes[dir] = true
		if !r.HasFrontmatter || r.ParseError {
			msg := "missing YAML frontmatter block"
			if r.HasFrontmatter {
				msg = "frontmatter is not parseable YAML"
			}
			fail("E1", r.Path, msg)
			continue
		}
		if r.OKFType == nil || strings.TrimSpace(*r.OKFType) == "" {
			fail("E2", r.Path, "missing required frontmatter field `type`")
		}
		if !nonemptyValue(valueMember(fm, "title")) || !nonemptyValue(valueMember(fm, "description")) {
			warn("W1", r.Path, "missing recommended `title` and/or `description`")
		}
		changed := valueMember(fm, "timestamp")
		if generated := valueMember(fm, "generated"); generated != nil {
			changed = valueMember(generated, "at")
		}
		if !nonemptyValue(changed) {
			warn("W3", r.Path, "missing `generated.at` (or legacy `timestamp`) for the last content change")
		}
		for _, msg := range optionalMetadataWarnings(fm) {
			warn("W6", r.Path, msg)
		}
	}
	ghosts, err := e.store.AllGhostEdges(ctx, id)
	if err != nil {
		return OkfReport{}, err
	}
	for _, g := range ghosts {
		warn("W2", g.Source, "broken link → `"+g.Destination+"` (may be not-yet-written knowledge)")
	}
	dirs := sortedSet(notes)
	for _, dir := range dirs {
		if !indexes[dir] {
			path := dir
			if path == "" {
				path = "/"
			}
			warn("W4", path, "directory has no index.md (progressive disclosure)")
		}
	}
	out.Conformant = len(out.Errors) == 0
	return out, nil
}
func sortedSet(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for p := range m {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}
func (e *Engine) OKFIndexes(ctx context.Context, ws string, id int64) (int, error) {
	done, err := e.admit()
	if err != nil {
		return 0, err
	}
	defer done()
	v, err := e.getScoped(ctx, ws, id)
	if err != nil {
		return 0, err
	}
	notes, err := e.store.AllNotes(ctx, id)
	if err != nil {
		return 0, err
	}
	version := json.RawMessage(`"0.2"`)
	if root, err := os.ReadFile(joinPath(v.RootPath, "index.md")); err == nil {
		p := ParseNote(string(root))
		candidate := bytes.TrimSpace(valueMember(p.Frontmatter, "okf_version"))
		if len(candidate) > 0 && (candidate[0] == '"' || candidate[0] == '-' || candidate[0] >= '0' && candidate[0] <= '9') {
			version = candidate
		}
	}
	dirs := map[string]bool{}
	for _, n := range notes {
		if n.Reserved {
			continue
		}
		dir := parentDir(n.Path)
		dirs[""] = true
		cur := ""
		for _, seg := range strings.Split(dir, "/") {
			if seg == "" {
				continue
			}
			if cur != "" {
				cur += "/"
			}
			cur += seg
			dirs[cur] = true
		}
	}
	all := sortedSet(dirs)
	written := 0
	for _, dir := range all {
		rel := "index.md"
		if dir != "" {
			rel = dir + "/index.md"
		}
		if _, err = e.absGuarded(v.RootPath, rel); err != nil {
			return written, err
		}
		parent, name, err := textParent(v.RootPath, rel)
		if err != nil {
			return written, err
		}
		before, err := textFileBytes(ctx, parent, name)
		closeFD(parent)
		if err != nil {
			return written, err
		}
		expected := ""
		if before != nil {
			expected = digest(before)
		}
		children, err := e.store.DirNotes(ctx, id, dir)
		if err != nil {
			return written, err
		}
		childDirs := []string{}
		for _, d := range all {
			if dir == "" {
				if d != "" && !strings.Contains(d, "/") {
					childDirs = append(childDirs, d)
				}
			} else if rest, ok := strings.CutPrefix(d, dir+"/"); ok && rest != "" && !strings.Contains(rest, "/") {
				childDirs = append(childDirs, d)
			}
		}
		if len(children) == 0 && len(childDirs) == 0 {
			continue
		}
		var md strings.Builder
		if dir == "" {
			md.WriteString("---\nokf_version: ")
			md.Write(version)
			md.WriteString("\n---\n\n")
		}
		title := basename(dir)
		if dir == "" {
			title = v.Name
		}
		md.WriteString("# " + title + "\n")
		if len(children) > 0 {
			md.WriteByte('\n')
			for _, n := range children {
				tail := ""
				if n.Description != nil && *n.Description != "" {
					tail = " - " + *n.Description
				}
				md.WriteString("* [" + n.Title + "](" + PercentEncodeSpaces(basename(n.Path)) + ")" + tail + "\n")
			}
		}
		if len(childDirs) > 0 {
			md.WriteString("\n# Subdirectories\n\n")
			for _, d := range childDirs {
				name := basename(d)
				md.WriteString("* [" + name + "](" + name + "/index.md)\n")
			}
		}
		e.mu.Lock()
		hook := e.okfHook
		e.okfHook = nil
		e.mu.Unlock()
		if hook != nil {
			hook()
		}
		if _, err = e.writeNote(ctx, ws, id, rel, md.String(), &expected, false); err != nil {
			return written, err
		}
		written++
	}
	e.rescanAfterMutation(ctx, id)
	return written, nil
}
