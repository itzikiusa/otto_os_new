package findingsrepo

import (
	"crypto/sha256"
	"encoding/hex"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"strconv"
	"strings"
	"unicode"
)

func lower(s string) string { return cases.Lower(language.Und).String(s) }
func opt(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
func normalizedBody(body string) string {
	r := []rune(strings.TrimSpace(body))
	if len(r) > 512 {
		r = r[:512]
	}
	return lower(string(r))
}
func hash(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }
func ComputeFingerprint(repo string, pr uint64, path, category *string, body string) string {
	return hash(repo + "|" + strconv.FormatUint(pr, 10) + "|" + lower(strings.TrimSpace(opt(path))) + "|" + lower(strings.TrimSpace(opt(category))) + "|" + normalizedBody(body))
}
func ComputeFindingFingerprint(repo string, pr uint64, path, category *string, anchor string) string {
	return hash("v2|" + repo + "|" + strconv.FormatUint(pr, 10) + "|" + lower(NormalizeFindingPath(opt(path))) + "|" + lower(strings.TrimSpace(opt(category))) + "|" + anchor)
}
func NormalizeFindingPath(path string) string {
	return strings.TrimPrefix(strings.TrimSpace(path), "./")
}
func NormalizeAnchorText(s string) string {
	var out strings.Builder
	pending := false
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.Is(unicode.Other_Alphabetic, r) {
			if pending && out.Len() > 0 {
				out.WriteByte(' ')
			}
			pending = false
			out.WriteString(lower(string(r)))
		} else {
			pending = true
		}
	}
	return out.String()
}
func FindingAnchor(line *string, title, body string) string {
	if line != nil {
		n := NormalizeAnchorText(*line)
		if len([]rune(n)) >= 8 {
			return "line:" + n
		}
	}
	if n := NormalizeAnchorText(title); n != "" {
		return "title:" + n
	}
	return "body:" + normalizedBody(body)
}
func FallbackDedupeKey(path *string, line *uint32, body string) string {
	bucket := uint32(4294967295)
	if line != nil {
		bucket = *line / 10
	}
	return hash(lower(strings.TrimSpace(opt(path))) + "|" + strconv.FormatUint(uint64(bucket), 10) + "|" + normalizedBody(body))
}
