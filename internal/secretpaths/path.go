package secretpaths

import (
	"os"
	"path/filepath"
	"strings"
)

// components follows Rust Path::components: repeated separators and interior
// CurDir collapse, ParentDir remains literal. Go filepath.Clean would consume it.
// componentCursor yields views into the original path without allocating.
// A leading CurDir is retained only at byte zero, exactly as in the frozen
// parser; ParentDir is always literal and repeated separators collapse.
type componentCursor struct {
	path   string
	offset int
}

func (c *componentCursor) next() (string, bool) {
	if c.offset == 0 && strings.HasPrefix(c.path, "/") {
		c.offset = 1
		return "/", true
	}
	for c.offset < len(c.path) {
		start, end := c.offset, len(c.path)
		if slash := strings.IndexByte(c.path[start:], '/'); slash >= 0 {
			end = start + slash
		}
		c.offset = end + 1
		part := c.path[start:end]
		if part == "" || part == "." && start != 0 {
			continue
		}
		return part, true
	}
	return "", false
}

func components(path string) []string {
	cursor := componentCursor{path: path}
	count := 0
	for {
		if _, ok := cursor.next(); !ok {
			break
		}
		count++
	}
	if count == 0 {
		return nil
	}
	out := make([]string, count)
	cursor.offset = 0
	for i := range out {
		out[i], _ = cursor.next()
	}
	return out
}
func render(parts []string) string {
	if len(parts) > 0 && parts[0] == "/" {
		return "/" + strings.Join(parts[1:], "/")
	}
	return strings.Join(parts, "/")
}
func hasPrefix(path, prefix string) bool {
	p, q := componentCursor{path: path}, componentCursor{path: prefix}
	for {
		part, more := q.next()
		if !more {
			return true
		}
		candidate, ok := p.next()
		if !ok || candidate != part {
			return false
		}
	}
}
func pathEqual(a, b string) bool {
	p, q := componentCursor{path: a}, componentCursor{path: b}
	for {
		x, moreP := p.next()
		y, moreQ := q.next()
		if moreP != moreQ || x != y {
			return false
		}
		if !moreP {
			return true
		}
	}
}
func appendPath(base, tail string) string {
	if strings.HasPrefix(tail, "/") {
		return tail
	}
	if base == "" {
		return tail
	}
	if strings.HasSuffix(base, "/") {
		return base + tail
	}
	return base + "/" + tail
}
func parent(path string) (string, bool) {
	p := components(path)
	if len(p) == 0 || len(p) == 1 && p[0] == "/" {
		return "", false
	}
	return render(p[:len(p)-1]), true
}
func filename(path string) *string {
	p := components(path)
	if len(p) == 0 {
		return nil
	}
	s := p[len(p)-1]
	if s == "/" || s == "." || s == ".." {
		return nil
	}
	return &s
}
func ancestors(path string) []string {
	out := []string{path}
	for {
		p, ok := parent(path)
		if !ok {
			break
		}
		out = append(out, p)
		path = p
	}
	return out
}
func StripFirmlink(path string) string {
	const prefix = "/System/Volumes/Data"
	if hasPrefix(path, prefix) {
		p := components(path)
		return render(append([]string{"/"}, p[len(components(prefix)):]...))
	}
	return path
}
func canonOrLexical(path string) string {
	if path != "" {
		if p, e := filepath.EvalSymlinks(path); e == nil {
			if absolute, e := filepath.Abs(p); e == nil {
				return StripFirmlink(absolute)
			}
		}
	}
	return StripFirmlink(path)
}

// CanonicalizeProspective canonicalizes the deepest existing ancestor before
// appending the missing tail. It never cleans away a symlink/parent sequence.
func CanonicalizeProspective(path string) *string {
	if !strings.HasPrefix(path, "/") {
		return nil
	}
	existing := path
	var tail []string
	for {
		if _, e := os.Stat(existing); e == nil {
			break
		}
		name := filename(existing)
		if name == nil {
			return nil
		}
		tail = append(tail, *name)
		p, ok := parent(existing)
		if !ok {
			return nil
		}
		existing = p
	}
	p, q := components(path), components(existing)
	if len(q) > len(p) {
		return nil
	}
	for i := range q {
		if p[i] != q[i] {
			return nil
		}
	}
	for _, part := range p[len(q):] {
		if part == "." || part == ".." || part == "/" {
			return nil
		}
	}
	out, e := filepath.EvalSymlinks(existing)
	if e != nil {
		return nil
	}
	for i := len(tail) - 1; i >= 0; i-- {
		out = appendPath(out, tail[i])
	}
	return &out
}
