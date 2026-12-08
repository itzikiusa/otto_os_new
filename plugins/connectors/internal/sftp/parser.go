// Package sftp implements the source OpenSSH SFTP batch protocol.
package sftp

import (
	"bytes"
	"errors"
	"github.com/itzikiusa/otto-plugin-connectors/internal/core"
	"strconv"
	"strings"
	"unicode"
)

const MaxListEntries = 20000
const ReadCap = 1024 * 1024

type Entry struct {
	Name          string  `json:"name"`
	Kind          string  `json:"kind"`
	Size          uint64  `json:"size"`
	Mtime         *string `json:"mtime"`
	Perms         string  `json:"perms"`
	SymlinkTarget *string `json:"symlink_target"`
}

func quoteChecked(path string) (string, error) {
	for _, r := range path {
		if unicode.IsControl(r) {
			return "", core.Error{Kind: core.Upstream, Detail: "path contains a control character (rejected for safety)"}
		}
	}
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(path) + `"`, nil
}

func quotePath(path string) (string, error) {
	if strings.HasPrefix(path, "-") {
		path = "./" + path
	}
	return quoteChecked(path)
}
func looksLikeMode(s string) bool {
	if len(s) < 10 || !strings.ContainsRune("-dlbcps", rune(s[0])) {
		return false
	}
	for _, b := range []byte(s[1:10]) {
		if !strings.ContainsRune("rwxsStT-", rune(b)) {
			return false
		}
	}
	return true
}
func listingFields(line string, fields *[8]string, keepNameSeparator bool) (string, bool) {
	rest := strings.TrimLeftFunc(line, unicode.IsSpace)
	for i := range fields {
		end := strings.IndexFunc(rest, unicode.IsSpace)
		if end < 0 {
			return "", false
		}
		fields[i] = rest[:end]
		if i == 7 && keepNameSeparator {
			rest = rest[end+1:]
		} else {
			rest = strings.TrimLeftFunc(rest[end:], unicode.IsSpace)
		}
	}
	return rest, true
}
func parseListing(out string, max int) ([]Entry, bool) {
	listing := listingWriter{max: max, entries: []Entry{}}
	_, err := listing.Write([]byte(out))
	if err == nil {
		err = listing.finish()
	}
	return listing.entries, errors.Is(err, errListingLimit)
}

func parseListingLine(raw []byte) (Entry, bool) {
	line := strings.TrimLeftFunc(strings.TrimSuffix(lossyUTF8(raw), "\r"), unicode.IsSpace)
	if !looksLikeMode(line) {
		return Entry{}, false
	}
	var fields [8]string
	name, ok := listingFields(line, &fields, true)
	if !ok || name == "" || name == "." {
		return Entry{}, false
	}
	size, _ := strconv.ParseUint(fields[4], 10, 64)
	mtime := strings.Join(fields[5:8], " ")
	kind := "other"
	switch fields[0][0] {
	case 'd':
		kind = "dir"
	case 'l':
		kind = "symlink"
	case '-':
		kind = "file"
	}
	return Entry{Name: name, Kind: kind, Size: size, Mtime: &mtime, Perms: fields[0]}, true
}

var errListingLimit = errors.New("SFTP listing entry limit exceeded")

type listingWriter struct {
	max       int
	entries   []Entry
	line      []byte
	oversized bool
}

func (w *listingWriter) Write(input []byte) (int, error) {
	const maxLineBytes = 64 * 1024
	for remaining := input; len(remaining) > 0; {
		line, rest, finished := bytes.Cut(remaining, []byte{'\n'})
		if !w.oversized {
			if len(w.line)+len(line) <= maxLineBytes {
				w.line = append(w.line, line...)
			} else {
				w.oversized = true
			}
		}
		if finished {
			if err := w.finish(); err != nil {
				return len(input) - len(rest), err
			}
			w.line = w.line[:0]
			w.oversized = false
		}
		remaining = rest
	}
	return len(input), nil
}

func (w *listingWriter) finish() error {
	if !w.oversized {
		if entry, ok := parseListingLine(w.line); ok {
			if len(w.entries) >= w.max {
				return errListingLimit
			}
			w.entries = append(w.entries, entry)
		}
	}
	return nil
}
func parsePWD(out string) string {
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if _, rest, ok := strings.Cut(line, ": "); ok {
			rest = strings.TrimSpace(rest)
			if strings.HasPrefix(rest, "/") {
				return rest
			}
		}
		if strings.HasPrefix(line, "/") {
			return line
		}
	}
	return ""
}
func fileProbeCommand(path string) (string, error) {
	if path == "" {
		return "", core.Error{Kind: core.Invalid, Detail: "invalid SFTP progress path"}
	}
	for _, r := range path {
		if unicode.IsControl(r) {
			return "", core.Error{Kind: core.Invalid, Detail: "invalid SFTP progress path"}
		}
	}
	var out strings.Builder
	out.WriteString(`@ls -ln "`)
	if !strings.HasPrefix(path, "/") {
		out.WriteString("./")
	}
	for _, r := range path {
		if strings.ContainsRune(`"\{}`, r) {
			out.WriteByte('\\')
		}
		out.WriteRune(r)
	}
	out.WriteByte('"')
	if out.Len() >= 8192 {
		return "", core.Error{Kind: core.Invalid, Detail: "SFTP progress path is too long"}
	}
	return out.String(), nil
}
func probeComponents(path string) string {
	parts := []string{}
	if strings.HasPrefix(path, "/") {
		parts = append(parts, "")
	}
	for _, part := range strings.Split(path, "/") {
		if part != "" && part != "." {
			parts = append(parts, part)
		}
	}
	return strings.Join(parts, "/")
}
func parseFileSize(out, path string) (uint64, bool) {
	var record string
	seen := false
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimLeftFunc(line, unicode.IsSpace)
		if looksLikeMode(line) {
			if seen {
				return 0, false
			}
			record = line
			seen = true
		}
	}
	if !seen || !strings.HasPrefix(record, "-") {
		return 0, false
	}
	var fields [8]string
	name, ok := listingFields(record, &fields, false)
	if !ok || probeComponents(name) != probeComponents(path) {
		return 0, false
	}
	size, e := strconv.ParseUint(fields[4], 10, 64)
	return size, e == nil
}
