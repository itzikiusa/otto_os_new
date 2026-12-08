// Package sftpruntime implements the source OpenSSH SFTP batch protocol.
package sftpruntime

import (
	"otto/internal/core"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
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
func listingFields(line string, keepNameSeparator bool) ([]string, string) {
	rest := strings.TrimLeftFunc(line, unicode.IsSpace)
	fields := make([]string, 0, 8)
	for i := 0; i < 8; i++ {
		end := strings.IndexFunc(rest, unicode.IsSpace)
		if end < 0 {
			return nil, ""
		}
		fields = append(fields, rest[:end])
		if i == 7 && keepNameSeparator {
			rest = rest[end+1:]
		} else {
			rest = strings.TrimLeftFunc(rest[end:], unicode.IsSpace)
		}
	}
	return fields, rest
}
func parseListing(out string, max int) ([]Entry, bool) {
	entries := []Entry{}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		line = strings.TrimLeftFunc(line, unicode.IsSpace)
		if !looksLikeMode(line) {
			continue
		}
		fields, name := listingFields(line, true)
		if len(fields) != 8 || name == "" || name == "." {
			continue
		}
		if len(entries) >= max {
			return entries, true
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
		var symlinkTarget *string
		if kind == "symlink" {
			if linkName, target, ok := strings.Cut(name, " -> "); ok && linkName != "" {
				name = linkName
				target = unescapeOctalUTF8(target)
				symlinkTarget = &target
			}
		}
		name = unescapeOctalUTF8(name)
		entries = append(entries, Entry{Name: name, Kind: kind, Size: size, Mtime: &mtime, Perms: fields[0], SymlinkTarget: symlinkTarget})
	}
	return entries, false
}
func parseHighOctalByte(s string) (byte, bool) {
	if len(s) < 4 || s[0] != '\\' {
		return 0, false
	}
	d0, d1, d2 := s[1], s[2], s[3]
	if (d0 != '2' && d0 != '3') || d1 < '0' || d1 > '7' || d2 < '0' || d2 > '7' {
		return 0, false
	}
	return byte(int(d0-'0')*64 + int(d1-'0')*8 + int(d2-'0')), true
}

// unescapeOctalUTF8 decodes contiguous OpenSSH strnvis 3-digit octal high-byte
// escapes (\200-\377) back into UTF-8 when the decoded bytes form valid UTF-8.
// Literal backslashes, ASCII octal sequences, and non-UTF-8 runs stay intact.
func unescapeOctalUTF8(s string) string {
	if !strings.ContainsRune(s, '\\') {
		return s
	}
	var out strings.Builder
	out.Grow(len(s))
	var run []byte
	for i := 0; i < len(s); {
		b, ok := parseHighOctalByte(s[i:])
		if !ok {
			out.WriteByte(s[i])
			i++
			continue
		}
		start := i
		run = append(run[:0], b)
		i += 4
		for i < len(s) {
			next, ok := parseHighOctalByte(s[i:])
			if !ok {
				break
			}
			run = append(run, next)
			i += 4
		}
		if utf8.Valid(run) {
			out.Write(run)
		} else {
			out.WriteString(s[start:i])
		}
	}
	return out.String()
}
func parsePWD(out string) string {
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if _, rest, ok := strings.Cut(line, ": "); ok {
			rest = strings.TrimSpace(rest)
			if strings.HasPrefix(rest, "/") {
				return unescapeOctalUTF8(rest)
			}
		}
		if strings.HasPrefix(line, "/") {
			return unescapeOctalUTF8(line)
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
	fields, name := listingFields(record, false)
	if len(fields) != 8 {
		return 0, false
	}
	want := probeComponents(path)
	if probeComponents(name) != want && probeComponents(unescapeOctalUTF8(name)) != want {
		return 0, false
	}
	size, e := strconv.ParseUint(fields[4], 10, 64)
	return size, e == nil
}
