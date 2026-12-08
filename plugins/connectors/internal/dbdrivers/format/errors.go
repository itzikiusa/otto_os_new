// Package format preserves structured database-error trailer text and suggestions.
// Native client adapters extract their own typed server errors into these helpers.
package format

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

func tag(out, tag string, v *string) string {
	if v == nil {
		return out
	}
	value := strings.TrimSpace(*v)
	if value == "" {
		return out
	}
	return out + "\n" + tag + ": " + strings.ReplaceAll(value, "\n", " ")
}
func PGMessage(message string, detail, hint *string, code string, position *uint64) string {
	out := strings.TrimSpace(message)
	out = tag(out, "DETAIL", detail)
	out = tag(out, "HINT", hint)
	out = tag(out, "SQLSTATE", &code)
	if position != nil {
		p := strconv.FormatUint(*position, 10)
		out = tag(out, "POSITION", &p)
	}
	return out
}
func MySQLMessage(message string, number uint16, state *string) string {
	n := strconv.FormatUint(uint64(number), 10)
	return tag(tag(strings.TrimSpace(message), "ERRNO", &n), "SQLSTATE", state)
}
func CHServerException(code int32, name, message string) string {
	body := strings.TrimSpace(message)
	for strings.HasPrefix(body, "DB::Exception:") {
		body = strings.TrimLeft(body[len("DB::Exception:"):], " \t\r\n")
	}
	if name == "" {
		name = "DB::Exception"
	}
	return CleanCHMessage(fmt.Sprintf("Code: %d. %s: %s", code, name, body))
}
func stackFrame(line string) bool {
	t := strings.TrimLeft(line, " \t\r\n")
	n := 0
	for n < len(t) && t[n] >= '0' && t[n] <= '9' {
		n++
	}
	return n > 0 && strings.HasPrefix(t[n:], ". ") && (strings.Contains(t, " @ 0x") || strings.HasPrefix(t, "0. "))
}
func CleanCHMessage(raw string) string {
	t := strings.ReplaceAll(raw, "\r\n", "\n")
	if i := strings.Index(t, "\nStack trace:"); i >= 0 {
		t = t[:i]
	}
	kept := []string{}
	for _, line := range strings.Split(t, "\n") {
		if stackFrame(line) {
			break
		}
		kept = append(kept, line)
	}
	t = strings.Join(kept, "\n")
	for strings.Contains(t, "DB::Exception: DB::Exception:") {
		t = strings.ReplaceAll(t, "DB::Exception: DB::Exception:", "DB::Exception:")
	}
	t = strings.TrimSpace(strings.ReplaceAll(t, "\nFORMAT JSONCompact", ""))
	if i := strings.LastIndex(t, " (version "); i >= 0 && strings.HasSuffix(t, ")") && !strings.Contains(t[i+1:], "\n") {
		t = strings.TrimRight(t[:i], " \t\r\n")
	}
	marker := "Expected one of: "
	if i := strings.Index(t, marker); i >= 0 {
		start := i + len(marker)
		rest := t[start:]
		end := len(rest)
		for _, sep := range []string{" (", "\n"} {
			if j := strings.Index(rest, sep); j >= 0 && j < end {
				end = j
			}
		}
		list := strings.TrimRight(strings.TrimRight(rest[:end], " \t\r\n"), ".")
		items := strings.Split(list, ", ")
		if len(items) > 6 {
			t = t[:start] + strings.Join(items[:6], ", ") + ", …." + rest[end:]
		}
	}
	return t
}
func CHTrailingException(body string) (string, bool) {
	from := max(0, len(body)-4096)
	for from < len(body) && !utf8.RuneStart(body[from]) {
		from++
	}
	tail := body[from:]
	search := tail
	found := -1
	for {
		index := strings.Index(search, "Code: ")
		if index < 0 {
			break
		}
		after := search[index+6:]
		digits := 0
		for digits < len(after) && after[digits] >= '0' && after[digits] <= '9' {
			digits++
		}
		if digits > 0 && strings.HasPrefix(after[digits:], ". ") {
			found = len(tail) - len(search) + index
		}
		search = search[index+6:]
	}
	if found < 0 {
		return "", false
	}
	return CleanCHMessage(strings.TrimRight(tail[found:], "\"}\n ")), true
}
func CHMidstreamMessage(exception string, rows *uint64) string {
	n := "unknown"
	if rows != nil {
		n = strconv.FormatUint(*rows, 10)
	}
	return CleanCHMessage(exception) + "\nSTREAMED_ROWS: " + n
}
func StripMongoNoise(text string) string {
	if i := strings.Index(text, ", labels: "); i >= 0 {
		text = text[:i]
	}
	return strings.TrimSpace(text)
}
func MongoSelectionMessage(message string) string {
	address := ""
	hasAddress := false
	if _, rest, ok := strings.Cut(message, "Address: "); ok {
		hasAddress = true
		address = rest
		if end := strings.IndexAny(address, ", }"); end >= 0 {
			address = address[:end]
		}
	}
	cause := ""
	hasError := false
	if _, rest, ok := strings.Cut(message, "Error: Kind: "); ok {
		hasError = true
		if i := strings.Index(rest, ", labels:"); i >= 0 {
			rest = rest[:i]
		}
		cause = strings.TrimSpace(rest)
	}
	if hasAddress && address != "" && hasError {
		return "Can't reach MongoDB at " + address + ": " + cause
	}
	if !hasAddress && hasError {
		return "Can't reach MongoDB: " + cause
	}
	if hasAddress && address != "" && !hasError {
		return "Can't reach MongoDB at " + address + ": no server answered in time"
	}
	return StripMongoNoise(message)
}

type Name struct{ Kind, Name string }

func TagValue(message, name string) (string, bool) {
	for _, line := range strings.Split(message, "\n") {
		if v, ok := strings.CutPrefix(line, name+": "); ok {
			return strings.TrimSpace(v), true
		}
	}
	return "", false
}
func quotedAfter(message, open, close string) (string, bool) {
	_, s, ok := strings.Cut(message, open)
	if !ok {
		return "", false
	}
	if i := strings.Index(s, close); i >= 0 {
		s = s[:i]
	}
	s = strings.TrimSpace(strings.TrimRight(s, "."))
	return s, s != ""
}
func lastPart(s string) string { p := strings.Split(s, "."); return p[len(p)-1] }
func UnknownName(engine, message string) (Name, bool) {
	message = strings.TrimPrefix(message, "upstream: ")
	kind, value, ok := "", "", false
	switch engine {
	case "mysql":
		errno, _ := TagValue(message, "ERRNO")
		if errno == "1054" {
			kind = "column"
			value, ok = quotedAfter(message, "Unknown column '", "'")
		} else if errno == "1146" {
			kind = "table"
			value, ok = quotedAfter(message, "Table '", "'")
			value = lastPart(value)
		}
	case "postgres":
		if strings.Contains(message, "HINT: Perhaps you meant") {
			break
		}
		code, _ := TagValue(message, "SQLSTATE")
		if code == "42703" {
			kind = "column"
			value, ok = quotedAfter(message, "column \"", "\"")
			if !ok && strings.HasPrefix(message, "column ") {
				fields := strings.Fields(strings.TrimPrefix(message, "column "))
				if len(fields) > 0 {
					value, ok = fields[0], true
				}
			}
			value = lastPart(value)
		} else if code == "42P01" {
			kind = "table"
			value, ok = quotedAfter(message, "relation \"", "\"")
			value = lastPart(value)
		}
	case "clickhouse":
		if strings.Contains(message, "Maybe you meant") {
			break
		}
		if rest, found := strings.CutPrefix(message, "Code: "); found {
			code, _, _ := strings.Cut(rest, ".")
			if code == "47" {
				kind = "column"
				value, ok = quotedAfter(message, "identifier `", "`")
				if !ok {
					value, ok = quotedAfter(message, "Missing columns: '", "'")
				}
			} else if code == "60" {
				kind = "table"
				value, ok = quotedAfter(message, "Table ", " ")
				if !ok {
					value, ok = quotedAfter(message, "identifier '", "'")
				}
				value = lastPart(value)
			}
		}
	}
	return Name{kind, value}, ok
}

type Candidate struct {
	Name      string
	Preferred bool
}

func NearestNames(token string, candidates []Candidate) []string {
	t := strings.ToLower(token)
	limit := max(1, min(2, (max(0, len([]rune(t))-1))/2))
	type match struct {
		name      string
		preferred bool
		distance  int
	}
	scored := []match{}
	seen := map[string]bool{}
	for _, c := range candidates {
		n := strings.ToLower(c.Name)
		if n == t {
			continue
		}
		d := osa(t, n)
		if d <= limit && !seen[c.Name] {
			seen[c.Name] = true
			scored = append(scored, match{c.Name, c.Preferred, d})
		}
	}
	sort.Slice(scored, func(i, j int) bool {
		a, b := scored[i], scored[j]
		if a.distance != b.distance {
			return a.distance < b.distance
		}
		if a.preferred != b.preferred {
			return a.preferred
		}
		return a.name < b.name
	})
	out := []string{}
	for _, v := range scored[:min(3, len(scored))] {
		out = append(out, v.name)
	}
	return out
}
func osa(a, b string) int {
	ar, br := []rune(a), []rune(b)
	d := make([][]int, len(ar)+1)
	for i := range d {
		d[i] = make([]int, len(br)+1)
		d[i][0] = i
	}
	for j := range d[0] {
		d[0][j] = j
	}
	for i := 1; i <= len(ar); i++ {
		for j := 1; j <= len(br); j++ {
			cost := 0
			if ar[i-1] != br[j-1] {
				cost = 1
			}
			d[i][j] = min(d[i-1][j]+1, d[i][j-1]+1, d[i-1][j-1]+cost)
			if i > 1 && j > 1 && ar[i-1] == br[j-2] && ar[i-2] == br[j-1] {
				d[i][j] = min(d[i][j], d[i-2][j-2]+1)
			}
		}
	}
	return d[len(ar)][len(br)]
}
func WithSuggestions(message string, names []string) string {
	if len(names) == 0 {
		return message
	}
	return message + "\nSUGGEST: " + strings.Join(names, ", ")
}
