package designhall

import (
	"encoding/json"
	"fmt"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"otto/internal/rustdebug"
	"otto/internal/sourcebase64"
	"strings"
)

func CleanTitle(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", invalidContent("title must not be empty")
	}
	return takeChars(s, 300), nil
}
func takeChars(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}
func CleanTags(tags []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, s := range tags {
		s = takeChars(strings.TrimSpace(s), 64)
		lower := cases.Lower(language.Und).String(s)
		if s != "" && !seen[lower] {
			seen[lower] = true
			out = append(out, s)
			if len(out) == 32 {
				break
			}
		}
	}
	return out
}
func jsonDepth(v any) int {
	max := 0
	switch x := v.(type) {
	case *orderedjson.Object:
		x.Range(func(_ string, c any) bool {
			if d := jsonDepth(c); d > max {
				max = d
			}
			return true
		})
		return 1 + max
	case []any:
		for _, c := range x {
			if d := jsonDepth(c); d > max {
				max = d
			}
		}
		return 1 + max
	}
	return 0
}
func BoundJSON(raw json.RawMessage, max int, what string) (json.RawMessage, error) {
	if raw == nil {
		raw = []byte("null")
	}
	v, e := orderedjson.Decode(raw)
	if e != nil {
		return nil, invalidContent(e.Error())
	}
	if v == nil {
		v = orderedjson.New()
	}
	if obj(v) == nil {
		return nil, invalidContent(what + " must be a JSON object")
	}
	if jsonDepth(v) > 8 {
		return nil, invalidContent(what + " nests deeper than 8 levels")
	}
	b, e := orderedjson.Marshal(v)
	if e != nil {
		return nil, e
	}
	if len(b) > max {
		return nil, core.Error{Kind: core.PayloadTooLarge, Detail: fmt.Sprintf("%s is %d bytes (cap %d)", what, len(b), max)}
	}
	return b, nil
}
func MergeMeta(meta, patch json.RawMessage) (json.RawMessage, error) {
	p, e := orderedjson.Decode(patch)
	if e != nil {
		return nil, invalidContent(e.Error())
	}
	o := obj(p)
	if o == nil {
		return nil, invalidContent("meta must be a JSON object")
	}
	v, e := orderedjson.Decode(meta)
	if e != nil {
		v = nil
	}
	m := obj(v)
	if m == nil {
		m = orderedjson.New()
	}
	o.Range(func(k string, v any) bool {
		if v == nil {
			m.Remove(k)
		} else {
			m.Set(k, v)
		}
		return true
	})
	return orderedjson.Marshal(m)
}
func CheckSignalPayload(kind string, raw json.RawMessage) error {
	v, e := orderedjson.Decode(raw)
	if e != nil {
		return invalidContent(e.Error())
	}
	for _, p := range [][2]string{{"restored", "from_version_id"}, {"reference_added", "target_artifact_id"}, {"forked", "source_artifact_id"}} {
		if p[0] == kind {
			if s, ok := get(v, p[1]).(string); !ok || strings.TrimSpace(s) == "" {
				return invalidContent("a " + kind + " signal needs payload." + p[1])
			}
		}
	}
	return nil
}

type Author struct {
	Kind, ID  string
	SessionID *string
}

func UserAuthor(id string) Author    { return Author{Kind: "user", ID: id} }
func SystemAuthor(tag string) Author { return Author{Kind: "system", ID: tag} }
func AuthorFromRequest(user string, kind, session *string) (Author, error) {
	k := "user"
	if kind != nil {
		k = *kind
	}
	if k != "user" && k != "agent" {
		return Author{}, invalidContent("author_kind must be user|agent, not " + rustdebug.Quote(k))
	}
	return Author{Kind: k, ID: user, SessionID: session}, nil
}

// DecodeContent preserves Option<Vec<u8>>: nil is omitted, an explicit empty
// string yields an owned nonnil empty slice. Shared leaf retains Rust errors.
func DecodeContent(content, encoded *string) ([]byte, error) {
	if content != nil && encoded != nil {
		return nil, invalidContent("send either `content` or `content_b64`, not both")
	}
	if content != nil {
		return []byte(*content), nil
	}
	if encoded == nil {
		return nil, nil
	}
	b, e := sourcebase64.DecodeStandard(strings.TrimSpace(*encoded))
	if e != nil {
		return nil, invalidContent("invalid base64: " + e.Error())
	}
	return b, nil
}

// SignalKinds returns an owned copy of the source closed vocabulary.
func SignalKinds() []string {
	return []string{"variant_chosen", "variant_accepted", "variant_rejected", "agent_draft", "edit_after_draft", "review_comment", "critique_finding", "a11y_fix", "brand_correction", "rule_feedback", "status_change", "shipped", "restored", "reference_added", "forked"}
}
