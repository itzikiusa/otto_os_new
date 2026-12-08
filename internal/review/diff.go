package review

import (
	"strings"
)

const DiffOmittedMarker = "(diff omitted: "

func trim(s string) string { return strings.TrimSpace(s) }
func sourceLines(s string) []string {
	if s == "" {
		return nil
	}
	out := strings.Split(s, "\n")
	terminated := strings.HasSuffix(s, "\n")
	if terminated {
		out = out[:len(out)-1]
	}
	for i := range out {
		if i < len(out)-1 || terminated {
			out[i] = strings.TrimSuffix(out[i], "\r")
		}
	}
	return out
}

func RenderDiff(diff DiffResponse, cap int) (string, bool) {
	var out strings.Builder
	type omission struct{ path, why string }
	omitted := []omission{}
	capped := false
	for _, file := range diff.Files {
		why := ""
		switch {
		case capped:
			why = "review size cap reached"
		case file.IsBinary:
			why = "binary file"
		case file.TooLarge != nil && *file.TooLarge:
			why = "file diff too large"
		case file.HunksOmitted != nil && *file.HunksOmitted && len(file.Hunks) == 0:
			why = "provider diff budget reached"
		}
		if why != "" {
			omitted = append(omitted, omission{file.Path, why})
			continue
		}
		var buf strings.Builder
		buf.WriteString("--- a/" + file.Path + "\n+++ b/" + file.Path + "\n")
		for _, h := range file.Hunks {
			buf.WriteString(h.Header + "\n")
			for _, l := range h.Lines {
				prefix := " "
				if l.Origin == "add" {
					prefix = "+"
				} else if l.Origin == "del" {
					prefix = "-"
				}
				buf.WriteString(prefix + l.Content)
				if !strings.HasSuffix(l.Content, "\n") {
					buf.WriteByte('\n')
				}
			}
		}
		if out.Len()+buf.Len() > cap {
			capped = true
			omitted = append(omitted, omission{file.Path, "review size cap reached"})
			continue
		}
		out.WriteString(buf.String())
	}
	partial := len(omitted) > 0 || diff.Truncated != nil && *diff.Truncated
	for _, o := range omitted {
		out.WriteString("--- a/" + o.path + "\n+++ b/" + o.path + "\n" + DiffOmittedMarker + o.why + " — read the file on disk)\n")
	}
	if diff.Truncated != nil && *diff.Truncated && len(omitted) == 0 {
		out.WriteString(DiffOmittedMarker + "the provider truncated this diff — some files may be missing)\n")
	}
	return out.String(), partial
}
func DiffIsPartial(s string) bool {
	for _, l := range sourceLines(s) {
		if strings.HasPrefix(l, DiffOmittedMarker) {
			return true
		}
	}
	return false
}
func ResolveBlocker(pr uint64, b *Branches, diff string) *string {
	var s string
	if DiffIsPartial(diff) {
		s = "partial diff (files omitted)"
	} else if pr != 0 && (b == nil || !b.CheckedOut) {
		s = "PR source not checked out"
	} else {
		return nil
	}
	return &s
}
func NormalizeFindingPath(s string) string { return strings.TrimPrefix(trim(s), "./") }
func DiffFilePaths(diff string) []string {
	out := []string{}
	push := func(raw string, side bool) {
		raw, _, _ = strings.Cut(raw, "\t")
		raw = trim(raw)
		if len(raw) >= 2 && strings.HasPrefix(raw, "\"") && strings.HasSuffix(raw, "\"") {
			raw = raw[1 : len(raw)-1]
		}
		if raw == "/dev/null" || raw == "" {
			return
		}
		if side {
			if strings.HasPrefix(raw, "a/") || strings.HasPrefix(raw, "b/") {
				raw = raw[2:]
			}
		}
		raw = NormalizeFindingPath(raw)
		if raw == "" {
			return
		}
		for _, p := range out {
			if p == raw {
				return
			}
		}
		out = append(out, raw)
	}
	lines := sourceLines(diff)
	for i, l := range lines {
		if old, ok := strings.CutPrefix(l, "--- "); ok {
			if i+1 < len(lines) {
				if newPath, ok := strings.CutPrefix(lines[i+1], "+++ "); ok {
					push(old, true)
					push(newPath, true)
				}
			}
		} else if p, ok := strings.CutPrefix(l, "rename from "); ok {
			push(p, false)
		} else if p, ok := strings.CutPrefix(l, "rename to "); ok {
			push(p, false)
		}
	}
	return out
}
