package vault

import (
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"strings"
)

// ResolveIndex preserves source case-collision and unique-basename semantics.
// The caller owns synchronization; an engine publishes immutable snapshots.
type ResolveIndex struct {
	byPath     map[string]string
	byBasename map[string][]string
}

func sourceLower(s string) string { return cases.Lower(language.Und).String(s) }
func NewResolveIndex(paths []string) *ResolveIndex {
	ix := &ResolveIndex{map[string]string{}, map[string][]string{}}
	for _, p := range paths {
		ix.Insert(p)
	}
	return ix
}
func basename(p string) string {
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[i+1:]
	}
	return p
}
func (ix *ResolveIndex) Insert(path string) {
	ix.Remove(path)
	lower := sourceLower(path)
	base := basename(lower)
	ix.byBasename[base] = append(ix.byBasename[base], path)
	ix.byPath[lower] = path
}
func (ix *ResolveIndex) Remove(path string) {
	lower := sourceLower(path)
	base := basename(lower)
	keep := ix.byBasename[base][:0]
	for _, p := range ix.byBasename[base] {
		if p != path {
			keep = append(keep, p)
		}
	}
	if len(keep) == 0 {
		delete(ix.byBasename, base)
	} else {
		ix.byBasename[base] = keep
	}
	if ix.byPath[lower] == path {
		delete(ix.byPath, lower)
		for _, p := range keep {
			if sourceLower(p) == lower {
				ix.byPath[lower] = p
				break
			}
		}
	}
}
func (ix *ResolveIndex) lookup(p string) *string {
	if found, ok := ix.byPath[sourceLower(p)]; ok {
		return &found
	}
	return nil
}
func (ix *ResolveIndex) Resolve(src, raw string) *string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	base := basename(raw)
	var candidates []string
	if strings.HasSuffix(asciiLower(base), ".md") {
		candidates = []string{raw}
	} else if strings.Contains(base, ".") {
		candidates = []string{raw, raw + ".md"}
	} else {
		candidates = []string{raw + ".md", raw}
	}
	for _, cand := range candidates {
		if strings.HasPrefix(cand, "/") {
			if hit := ix.lookup(cand[1:]); hit != nil {
				return hit
			}
			continue
		}
		dir := ""
		if i := strings.LastIndexByte(src, '/'); i >= 0 {
			dir = src[:i]
		}
		if joined := JoinNormalize(dir, cand); joined != nil {
			if hit := ix.lookup(*joined); hit != nil {
				return hit
			}
		}
		if hit := ix.lookup(cand); hit != nil {
			return hit
		}
		if !strings.Contains(cand, "/") {
			if paths := ix.byBasename[sourceLower(cand)]; len(paths) == 1 {
				v := paths[0]
				return &v
			}
		}
	}
	return nil
}
func JoinNormalize(dir, rel string) *string {
	var parts []string
	if dir != "" {
		parts = strings.Split(dir, "/")
	}
	for _, seg := range strings.Split(rel, "/") {
		switch seg {
		case "", ".":
		case "..":
			if len(parts) == 0 {
				return nil
			}
			parts = parts[:len(parts)-1]
		default:
			parts = append(parts, seg)
		}
	}
	s := strings.Join(parts, "/")
	return &s
}
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}

func (ix *ResolveIndex) Clone() *ResolveIndex {
	out := NewResolveIndex(nil)
	for k, v := range ix.byPath {
		out.byPath[k] = v
	}
	for k, v := range ix.byBasename {
		out.byBasename[k] = append([]string(nil), v...)
	}
	return out
}
