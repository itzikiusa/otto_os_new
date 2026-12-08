// Package insightsarchive verifies the host-selected saved-report artifacts used by the preview worker.
package insightsarchive

import (
	"otto/internal/core"
	"otto/internal/transcript"
	"strings"
)

type Kind uint8

const (
	Day Kind = iota
	Week
	Month
)

func (k Kind) Period() string { return [...]string{"day", "week", "month"}[k] }
func (k Kind) Word() string   { return [...]string{"daily", "weekly", "monthly"}[k] }
func FromPeriod(s string) (Kind, bool) {
	switch asciiLower(strings.TrimSpace(s)) {
	case "day", "daily":
		return Day, true
	case "week", "weekly":
		return Week, true
	case "month", "monthly":
		return Month, true
	}
	return 0, false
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
func ParsePeriodFromFilename(name, word string) (string, string, bool) {
	stem := ""
	for _, prefix := range []string{"report-", "summary-", "metrics-"} {
		if strings.HasPrefix(name, prefix) {
			stem = strings.TrimPrefix(name, prefix)
			break
		}
	}
	if stem == "" {
		return "", "", false
	}
	if i := strings.LastIndexByte(stem, '.'); i >= 0 {
		stem = stem[:i]
	}
	rest, ok := strings.CutPrefix(stem, word+"-")
	if !ok {
		return "", "", false
	}
	a, b, ok := strings.Cut(rest, "_")
	if !ok || len(a) != 8 || len(b) != 8 {
		return "", "", false
	}
	for _, c := range a + b {
		if c < '0' || c > '9' {
			return "", "", false
		}
	}
	return a, b, true
}

// ParseKey decodes the existing lexical report key and its exact error distinctions.
func ParseKey(key string) (Kind, string, string, error) {
	k, r, ok := strings.Cut(key, ":")
	if !ok {
		return 0, "", "", core.Error{Kind: core.Invalid, Detail: "invalid report key"}
	}
	kind, ok := FromPeriod(k)
	if !ok {
		return 0, "", "", core.Error{Kind: core.Invalid, Detail: "invalid report kind"}
	}
	start, end, ok := ParsePeriodFromFilename("report-"+kind.Word()+"-"+r+".html", kind.Word())
	if !ok {
		return 0, "", "", core.Error{Kind: core.Invalid, Detail: "invalid report period"}
	}
	return kind, start, end, nil
}

func ArtifactStem(dir, key string) (string, string, bool) {
	kind, start, end, err := ParseKey(key)
	if err != nil {
		return "", "", false
	}
	return transcript.JoinPath(dir, kind.Word()), kind.Word() + "-" + start + "_" + end, true
}
