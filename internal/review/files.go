package review

import (
	"errors"
	"fmt"
	"io"
	"os"
	"otto/internal/transcript"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// AnchorCache is per run and caller-owned, as the source mutable HashMap is.
// Nil slices cache failed reads; ordinary source symlink following is preserved.
type AnchorCache map[string][]string

func NewAnchorCache() AnchorCache { return AnchorCache{} }
func AnchoredLineText(repo, path string, line uint32, cache AnchorCache) *string {
	p := NormalizeFindingPath(path)
	if p == "" || filepath.IsAbs(p) {
		return nil
	}
	for _, c := range strings.Split(p, "/") {
		if c == ".." {
			return nil
		}
	}
	lines, exists := cache[p]
	if !exists {
		if b, e := os.ReadFile(transcript.JoinPath(repo, p)); e == nil && utf8.Valid(b) {
			lines = sourceLines(string(b))
		}
		cache[p] = lines
	}
	if line == 0 || uint64(line) > uint64(len(lines)) {
		return nil
	}
	v := lines[int(line)-1]
	return &v
}
func ExcludeOttoDir(repo string) error {
	dot := transcript.JoinPath(repo, ".git")
	gitdir := dot
	info, e := os.Stat(dot)
	if e != nil || !info.IsDir() {
		b, e := os.ReadFile(dot)
		if e != nil {
			return e
		}
		if !utf8.Valid(b) {
			return fmt.Errorf("stream did not contain valid UTF-8")
		}
		d, ok := strings.CutPrefix(trim(string(b)), "gitdir:")
		if !ok {
			return nil
		}
		d = trim(d)
		if filepath.IsAbs(d) {
			gitdir = d
		} else {
			gitdir = transcript.JoinPath(repo, d)
		}
		if b, e := os.ReadFile(transcript.JoinPath(gitdir, "commondir")); e == nil && utf8.Valid(b) {
			d = trim(string(b))
			if filepath.IsAbs(d) {
				gitdir = d
			} else {
				gitdir = transcript.JoinPath(gitdir, d)
			}
		}
	}
	infodir := transcript.JoinPath(gitdir, "info")
	if e := os.MkdirAll(infodir, 0777); e != nil {
		return e
	}
	path := transcript.JoinPath(infodir, "exclude")
	b, e := os.ReadFile(path)
	if e != nil && !errors.Is(e, os.ErrNotExist) {
		return e
	}
	for _, l := range sourceLines(strings.ToValidUTF8(string(b), "�")) {
		switch trim(l) {
		case "/.otto/", ".otto/", "/.otto", ".otto":
			return nil
		}
	}
	body := "# Otto review notes (local only)\n/.otto/\n"
	if len(b) > 0 && b[len(b)-1] != '\n' {
		body = "\n" + body
	}
	return appendFile(path, body)
}
func appendFile(path, body string) error {
	f, e := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0666)
	if e != nil {
		return e
	}
	_, e = io.WriteString(f, body)
	ce := f.Close()
	if e != nil {
		return e
	}
	return ce
}
func AppendToReviewFile(repo string, pr uint64, c Comment) error {
	dir := transcript.JoinPath(repo, ".otto")
	if e := os.MkdirAll(dir, 0777); e != nil {
		return e
	}
	_ = ExcludeOttoDir(repo)
	path := transcript.JoinPath(dir, fmt.Sprintf("pr-%d-review.md", pr))
	_, e := os.Stat(path)
	body := ""
	if e != nil {
		body = fmt.Sprintf("# PR #%d Review\n\n", pr)
	}
	loc := ""
	if c.Path != nil {
		if c.Line != nil {
			loc = fmt.Sprintf(" (`%s` line %d)", *c.Path, *c.Line)
		} else {
			loc = " (`" + *c.Path + "`)"
		}
	}
	body += fmt.Sprintf("- **[%s]**%s %s\n", c.Severity, loc, c.Body)
	return appendFile(path, body)
}
