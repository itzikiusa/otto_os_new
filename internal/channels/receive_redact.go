package channels

import (
	"otto/internal/redact"
	"strings"
	"unicode"
)

const receiveRedacted = "[redacted]"

var receiveStrongFlags = []string{"--password", "--passwd", "--pass", "--token", "--api-key", "--apikey", "--secret", "--client-secret", "--access-token", "--auth-token"}
var receiveWeakTriggers = []string{"bearer", "basic", "token", "authorization", "x-api-key", "api-key", "apikey", "private-token", "x-auth-token"}
var receiveSensitiveParts = []string{"password", "passwd", "secret", "token", "api_key", "apikey", "api-key", "access_key", "accesskey", "private_key", "credential", "authorization", "cookie"}

// redactSecrets preserves source shell-word state and whitespace. Core shapes
// run last so final replies may retain email addresses without leaking tokens.
func redactSecrets(text string, keepEmails bool) string {
	text = receiveCollapsePEM(text)
	var out strings.Builder
	var strong, weak, user, mysql bool
	start := 0
	flush := func(end int) {
		if end == start {
			return
		}
		w := text[start:end]
		lo, hi := receiveTrimBounds(w, "\"'`()[],;:<>{}")
		core := w[lo:hi]
		lower := receiveASCIILower(core)
		wasStrong, wasWeak, wasUser := strong, weak, user
		strong = receiveContains(receiveStrongFlags, lower)
		weak = receiveContains(receiveWeakTriggers, lower)
		user = lower == "-u" || lower == "--user"
		base := lower[strings.LastIndex(lower, "/")+1:]
		mysql = mysql || strings.HasPrefix(base, "mysql") || strings.HasPrefix(base, "mariadb")
		out.WriteString(receiveRedactWord(w, lo, hi, keepEmails, wasStrong, wasWeak && !weak, wasUser, mysql))
	}
	for i, r := range text {
		if unicode.IsSpace(r) {
			flush(i)
			out.WriteRune(r)
			start = i + len(string(r))
		}
	}
	flush(len(text))
	return out.String()
}
func receiveASCIILower(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + 32
		}
		return r
	}, s)
}
func receiveContains(xs []string, s string) bool {
	for _, v := range xs {
		if v == s {
			return true
		}
	}
	return false
}
func receiveTrimBounds(s, cut string) (int, int) {
	lo := len(s) - len(strings.TrimLeft(s, cut))
	hi := len(strings.TrimRight(s, cut))
	if hi < lo {
		hi = lo
	}
	return lo, hi
}
func receiveReplace(w string, lo, hi int) string {
	if lo == hi {
		return receiveRedacted
	}
	return w[:lo] + receiveRedacted + w[hi:]
}
func receiveTokenLike(s string) bool {
	upper := 0
	lower, digit := false, false
	for _, r := range s {
		switch {
		case r >= 'A' && r <= 'Z':
			upper++
		case r >= 'a' && r <= 'z':
			lower = true
		case r >= '0' && r <= '9':
			digit = true
		case strings.ContainsRune("-_.+/=~", r):
		default:
			return false
		}
	}
	return len(s) >= 8 && (digit || strings.HasSuffix(s, "=") || upper >= 2 && lower)
}
func receiveRedactWord(w string, lo, hi int, keep, strong, weak, user, mysql bool) string {
	core := w[lo:hi]
	if core == "" {
		return w
	}
	if strong || weak && receiveTokenLike(core) {
		return receiveReplace(w, lo, hi)
	}
	if c := strings.Index(core, ":"); user && c >= 0 && !strings.Contains(core, "://") && c+1 < len(core) {
		return receiveReplace(w, lo+c+1, hi)
	}
	if eq := strings.Index(w, "="); eq >= 0 {
		key := strings.TrimLeft(w[:eq], "-\"'`")
		value := w[eq+1:]
		vl, vh := receiveTrimBounds(value, "\"';,")
		if key != "" && vl != vh {
			for _, p := range receiveSensitiveParts {
				if strings.Contains(receiveASCIILower(key), p) {
					return w[:eq+1] + receiveReplace(value, vl, vh)
				}
			}
		}
	}
	if scheme := strings.Index(w, "://"); scheme >= 0 {
		end := scheme + 3
		rest := w[end:]
		if at := strings.Index(rest, "@"); at >= 0 {
			info := rest[:at]
			if !strings.Contains(info, "/") {
				if colon := strings.Index(info, ":"); colon >= 0 && colon+1 < len(info) {
					return w[:end] + info[:colon] + ":" + receiveRedacted + rest[at:]
				}
			}
		}
	}
	if mysql && strings.HasPrefix(core, "-p") && !strings.HasPrefix(core, "--") && len(core) > 2 {
		return receiveReplace(w, lo+2, hi)
	}
	r := redact.RedactText(w)
	if len(r.Hits) == 0 {
		return w
	}
	onlyEmail := true
	for _, h := range r.Hits {
		if h.Kind != "email" {
			onlyEmail = false
		}
	}
	if keep && onlyEmail {
		return w
	}
	return r.Value
}
func receiveCollapsePEM(s string) string {
	var out strings.Builder
	for {
		start := strings.Index(s, "-----BEGIN")
		if start < 0 {
			out.WriteString(s)
			break
		}
		out.WriteString(s[:start])
		tail := s[start:]
		end := strings.Index(tail, "-----END")
		if end < 0 {
			out.WriteString(tail)
			break
		}
		close := len(tail)
		if n := strings.IndexByte(tail[end:], '\n'); n >= 0 {
			close = end + n
		}
		out.WriteString(receiveRedacted)
		s = tail[close:]
	}
	return out.String()
}
