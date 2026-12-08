package proof

import (
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"otto/internal/orderedjson"
	"sort"
	"strings"
	"unicode/utf8"
)

func sourceLower(value string) string { return cases.Lower(language.Und).String(value) }
func CIArtifactStatus(state string) ArtifactStatus {
	switch sourceLower(strings.TrimSpace(state)) {
	case "success", "passed", "passing", "ok", "green":
		return ArtifactPassed
	case "failure", "failed", "failing", "error", "red", "canceled", "cancelled":
		return ArtifactFailed
	case "pending", "running", "in_progress", "queued", "expected", "waiting":
		return ArtifactPending
	default:
		return ArtifactInfo
	}
}
func HTTPEvidenceStatus(code uint16) ArtifactStatus {
	switch {
	case code == 0 || code >= 400:
		return ArtifactFailed
	case code >= 200 && code <= 299:
		return ArtifactPassed
	default:
		return ArtifactInfo
	}
}
func ReadEvidenceStatus(hasError bool) ArtifactStatus {
	if hasError {
		return ArtifactFailed
	}
	return ArtifactPassed
}
func canonicalize(value any) any {
	switch v := value.(type) {
	case *orderedjson.Object:
		keys := []string{}
		v.Range(func(k string, _ any) bool { keys = append(keys, k); return true })
		sort.Strings(keys)
		o := orderedjson.New()
		for _, k := range keys {
			x, _ := v.Get(k)
			o.Set(k, canonicalize(x))
		}
		return o
	case []any:
		a := make([]any, len(v))
		for i, x := range v {
			a[i] = canonicalize(x)
		}
		return a
	default:
		return value
	}
}
func BundleSHA256(value any) (string, error) {
	raw, err := orderedjson.Marshal(value)
	if err != nil {
		return "", err
	}
	v, err := orderedjson.Decode(raw)
	if err != nil {
		return "", err
	}
	raw, err = orderedjson.Marshal(canonicalize(v))
	if err != nil {
		return "", err
	}
	return ContentSHA256(string(raw)), nil
}

type PRConsistencyInput struct {
	Title, Description               string
	FilesChanged                     []string
	Additions, Deletions             uint32
	HasPassingTests, HasFailingTests bool
}
type PRConsistencyCheck struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	Passed bool   `json:"passed"`
	Weight uint8  `json:"weight"`
	Detail string `json:"detail"`
}
type PRConsistencyReport struct {
	Score    uint8                `json:"score"`
	Passed   bool                 `json:"passed"`
	HardFail bool                 `json:"hard_fail"`
	Checks   []PRConsistencyCheck `json:"checks"`
}

func pathTokens(path string) []string {
	for strings.HasPrefix(path, "./") {
		path = strings.TrimPrefix(path, "./")
	}
	p := sourceLower(path)
	parts := strings.Split(p, "/")
	out := []string{}
	if len(parts[0]) >= 3 {
		out = append(out, parts[0])
	}
	stem := strings.Split(parts[len(parts)-1], ".")[0]
	if len(stem) >= 3 {
		out = append(out, stem)
	}
	return out
}
func CheckPRConsistency(input PRConsistencyInput) PRConsistencyReport {
	desc, title := strings.TrimSpace(input.Description), strings.TrimSpace(input.Title)
	lower := sourceLower(desc)
	loc := input.Additions + input.Deletions
	descOK := len(desc) >= 40
	titleOK := utf8.RuneCountInString(title) >= 8 && utf8.RuneCountInString(title) <= 140
	mentions := len(input.FilesChanged) == 0
	for _, path := range input.FilesChanged {
		for _, token := range pathTokens(path) {
			mentions = mentions || strings.Contains(lower, token)
		}
	}
	testing := loc == 0
	for _, needle := range []string{"test", "tested", "verif", "ci ", "ci.", "coverage"} {
		testing = testing || strings.Contains(lower, needle)
	}
	claims := false
	for _, needle := range []string{"tests pass", "all tests pass", "tests passing", "tests green", "test suite passes", "passing tests", "all green", "ci green", "ci passes", "tests succeed"} {
		claims = claims || strings.Contains(lower, needle)
	}
	falseClaim := claims && (input.HasFailingTests || !input.HasPassingTests)
	checks := []PRConsistencyCheck{}
	add := func(key, label string, passed bool, weight uint8, yes, no string) {
		detail := no
		if passed {
			detail = yes
		}
		checks = append(checks, PRConsistencyCheck{key, label, passed, weight, detail})
	}
	add("description", "Description is substantive", descOK, 20, "≥40 chars", "too short / empty")
	add("title", "Title is sane", titleOK, 10, "ok", "empty or implausible length")
	add("mentions_change", "Mentions the actual change", mentions, 25, "references a changed area", "does not reference any changed file/dir")
	add("testing_section", "Has testing notes for a code change", testing, 15, "ok", "code changed but no testing notes")
	add("no_false_test_claim", "No false 'tests pass' claim", !falseClaim, 30, "claims match evidence", "claims tests pass but evidence shows failing/absent tests")
	score := uint32(0)
	for _, c := range checks {
		if c.Passed {
			score += uint32(c.Weight)
		}
	}
	return PRConsistencyReport{uint8(min(score, 100)), !falseClaim && score >= PRConsistencyThreshold, falseClaim, checks}
}
func PRCheckArtifactStatus(report PRConsistencyReport) ArtifactStatus {
	if report.HardFail {
		return ArtifactFailed
	}
	if report.Passed {
		return ArtifactPassed
	}
	return ArtifactInfo
}
