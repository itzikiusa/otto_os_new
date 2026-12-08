package review

import (
	"crypto/sha256"
	"encoding/hex"
	"math"
	"sort"
	"strconv"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"otto/internal/orderedjson"
)

func formatUint(v uint64) string  { return strconv.FormatUint(v, 10) }
func sourceLower(s string) string { return cases.Lower(language.Und).String(s) }
func FallbackDedupeKey(path *string, line *uint32, body string) string {
	p := ""
	if path != nil {
		p = sourceLower(trim(*path))
	}
	n := uint32(math.MaxUint32)
	if line != nil {
		n = *line / 10
	}
	r := []rune(trim(body))
	if len(r) > 512 {
		r = r[:512]
	}
	sum := sha256.Sum256([]byte(p + "|" + formatUint(uint64(n)) + "|" + sourceLower(string(r))))
	return hex.EncodeToString(sum[:])
}
func optionalLess[T ~string | ~uint32](a, b *T) int {
	if a == nil {
		if b == nil {
			return 0
		}
		return -1
	}
	if b == nil {
		return 1
	}
	if *a < *b {
		return -1
	}
	if *a > *b {
		return 1
	}
	return 0
}
func DeterministicSummary(batches [][]Finding) string {
	type slot struct {
		f                Finding
		rank             uint8
		agreement, order int
	}
	slots := []slot{}
	keys := map[string]int{}
	for _, batch := range batches {
		for _, f := range batch {
			key := FallbackDedupeKey(f.Path, f.Line, f.Body)
			if i, ok := keys[key]; ok {
				slots[i].agreement++
				rank := SeverityRank(f.Severity)
				if rank < slots[i].rank {
					slots[i].rank = rank
					slots[i].f = cloneFinding(f)
				}
			} else {
				keys[key] = len(slots)
				slots = append(slots, slot{cloneFinding(f), SeverityRank(f.Severity), 1, len(slots)})
			}
		}
	}
	sort.SliceStable(slots, func(i, j int) bool {
		a, b := slots[i], slots[j]
		if a.rank != b.rank {
			return a.rank < b.rank
		}
		if a.agreement != b.agreement {
			return a.agreement > b.agreement
		}
		if cmp := optionalLess(a.f.Path, b.f.Path); cmp != 0 {
			return cmp < 0
		}
		if cmp := optionalLess(a.f.Line, b.f.Line); cmp != 0 {
			return cmp < 0
		}
		return a.order < b.order
	})
	type merged struct {
		Path         *string `json:"path"`
		Line         *uint32 `json:"line"`
		Severity     string  `json:"severity"`
		Category     *string `json:"category"`
		Title        string  `json:"title"`
		Body         string  `json:"body"`
		Evidence     string  `json:"evidence"`
		Reasoning    string  `json:"reasoning"`
		SuggestedFix *string `json:"suggested_fix"`
	}
	out := []merged{}
	for _, s := range slots {
		lines := sourceLines(s.f.Body)
		title := ""
		if len(lines) > 0 {
			r := []rune(lines[0])
			if len(r) > 120 {
				r = r[:120]
			}
			title = string(r)
		}
		plural := ""
		if s.agreement != 1 {
			plural = "s"
		}
		out = append(out, merged{s.f.Path, s.f.Line, s.f.Severity, nil, title, s.f.Body, s.f.Body, "deterministic fallback — reported by " + strconv.Itoa(s.agreement) + " agent" + plural, nil})
	}
	raw, e := orderedjson.Marshal(out)
	if e != nil {
		return "[]"
	}
	return string(raw)
}
