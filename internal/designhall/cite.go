package designhall

import (
	"encoding/json"
	"otto/internal/orderedjson"
	"strconv"
	"strings"
	"unicode"
)

const MaxCitations = 64

type OfferedRef struct {
	Label      string  `json:"label"`
	ArtifactID string  `json:"artifact_id"`
	VersionID  *string `json:"version_id"`
	Seq        *int64  `json:"seq"`
	Title      string  `json:"title"`
	Studio     string  `json:"studio"`
	Format     string  `json:"format"`
	Status     string  `json:"status"`
	Source     string  `json:"source"`
}
type CitedRef struct {
	Label      string  `json:"label"`
	ArtifactID string  `json:"artifact_id"`
	VersionID  *string `json:"version_id"`
	Seq        *int64  `json:"seq"`
}
type CitationReport struct {
	Cited      []CitedRef `json:"cited"`
	Unverified []string   `json:"unverified"`
	Why        *string    `json:"why"`
}

func citationLabel(token string) string {
	if len(token) < 2 || (token[0] != 'R' && token[0] != 'r') {
		return ""
	}
	digits := token[1:]
	if len(digits) > 3 {
		return ""
	}
	for _, b := range []byte(digits) {
		if b < '0' || b > '9' {
			return ""
		}
	}
	n, _ := strconv.Atoi(digits)
	if n < 1 {
		return ""
	}
	return "R" + strconv.Itoa(n)
}

// ScanCitationMarkers accepts only pure R<digits> bracket groups, in first mention order.
func ScanCitationMarkers(text string) []string {
	out := []string{}
	for {
		open := strings.IndexByte(text, '[')
		if open < 0 {
			break
		}
		after := text[open+1:]
		close := strings.IndexByte(after, ']')
		if close < 0 {
			break
		}
		inner := after[:close]
		text = after[close+1:]
		if len(inner) == 0 || len(inner) > 48 {
			continue
		}
		tokens := strings.FieldsFunc(inner, func(c rune) bool { return c == ',' || unicode.IsSpace(c) })
		labels := []string{}
		valid := len(tokens) > 0
		for _, t := range tokens {
			label := citationLabel(t)
			if label == "" {
				valid = false
				break
			}
			labels = append(labels, label)
		}
		if valid {
			for _, l := range labels {
				if !inStrings(l, out) && len(out) < MaxCitations {
					out = append(out, l)
				}
			}
		}
	}
	return out
}
func resolveCitation(offered []OfferedRef, text string) *OfferedRef {
	if label := citationLabel(text); label != "" {
		for i := range offered {
			if offered[i].Label == label {
				return &offered[i]
			}
		}
		return nil
	}
	uri := text
	if !strings.HasPrefix(uri, "otto://") {
		uri = DesignURIPrefix + uri
	}
	parsed := ParseDesignURI(uri)
	if parsed == nil {
		return nil
	}
	for i := range offered {
		ref := &offered[i]
		if ref.ArtifactID == parsed.ArtifactID {
			if parsed.Version.Kind == VersionSeq && (ref.Seq == nil || *ref.Seq != parsed.Version.Seq) {
				return nil
			}
			return ref
		}
	}
	return nil
}

// VerifyCitations verifies markers and optional provenance against exactly the offered set.
func VerifyCitations(offered []OfferedRef, reply string, provenance json.RawMessage) CitationReport {
	out := CitationReport{Cited: []CitedRef{}, Unverified: []string{}}
	raw := ScanCitationMarkers(reply)
	value, _ := orderedjson.Decode(provenance)
	if refs, ok := get(value, "refs").([]any); ok {
		for i, r := range refs {
			if i >= MaxCitations {
				break
			}
			if text, ok := r.(string); ok {
				text = strings.TrimSpace(text)
				if text != "" {
					text = strings.TrimRight(strings.TrimLeft(text, "["), "]")
					if !inStrings(text, raw) {
						raw = append(raw, text)
					}
				}
			}
		}
	}
	if why, ok := get(value, "why").(string); ok {
		why = takeChars(strings.TrimSpace(why), 300)
		if why != "" {
			out.Why = ptr(why)
		}
	}
	for i, c := range raw {
		if i >= MaxCitations {
			break
		}
		ref := resolveCitation(offered, c)
		if ref == nil {
			text := takeChars(c, 120)
			if !inStrings(text, out.Unverified) {
				out.Unverified = append(out.Unverified, text)
			}
			continue
		}
		seen := false
		for _, existing := range out.Cited {
			seen = seen || existing.Label == ref.Label
		}
		if seen {
			continue
		}
		copy := CitedRef{Label: ref.Label, ArtifactID: ref.ArtifactID}
		if ref.VersionID != nil {
			copy.VersionID = ptr(*ref.VersionID)
		}
		if ref.Seq != nil {
			seq := *ref.Seq
			copy.Seq = &seq
		}
		out.Cited = append(out.Cited, copy)
	}
	return out
}
