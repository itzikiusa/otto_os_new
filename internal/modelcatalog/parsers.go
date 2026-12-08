// Package modelcatalog ports the source runtime-discovered provider catalog.
// No hardcoded model lists or provider credentials are used.
package modelcatalog

import (
	"otto/internal/orderedjson"
	"sort"
	"strings"
)

type Pair struct{ ID, Label string }

func idchar(c byte) bool { return c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '.' }
func tokens(text, prefix string) []string {
	out := []string{}
	from := 0
	for from < len(text) {
		i := strings.Index(text[from:], prefix)
		if i < 0 {
			break
		}
		start := from + i
		from = start + len(prefix)
		if start > 0 && idchar(text[start-1]) {
			continue
		}
		end := start
		for end < len(text) && idchar(text[end]) {
			end++
		}
		token := strings.TrimRight(text[start:end], ".-")
		if len(token) > len(prefix) && !contains(out, token) {
			out = append(out, token)
		}
	}
	return out
}
func contains(v []string, s string) bool {
	for _, x := range v {
		if x == s {
			return true
		}
	}
	return false
}
func ExtractClaudeIDs(text string) []string {
	out := []string{}
	for _, t := range tokens(text, "claude-") {
		rest := strings.TrimPrefix(t, "claude-")
		for _, f := range []string{"fable", "mythos", "opus", "sonnet", "haiku"} {
			if tail, ok := strings.CutPrefix(rest, f+"-"); ok && tail != "" {
				valid := true
				for _, s := range strings.Split(tail, "-") {
					if s == "" {
						valid = false
					}
					for i := range len(s) {
						if s[i] < '0' || s[i] > '9' {
							valid = false
						}
					}
				}
				if valid {
					out = append(out, t)
				}
				break
			}
		}
	}
	return out
}
func ExtractCodexIDs(text string) []string {
	out := []string{}
	from := 0
	for from < len(text) {
		i := strings.Index(text[from:], "<code")
		if i < 0 {
			break
		}
		start := from + i
		gt := strings.IndexByte(text[start:], '>')
		if gt < 0 {
			break
		}
		inner := start + gt + 1
		end := strings.Index(text[inner:], "</code>")
		if end < 0 {
			break
		}
		from = inner + end
		s := strings.TrimSpace(text[inner:from])
		ok := strings.HasPrefix(s, "gpt-") && len(s) > 4 && s[4] >= '0' && s[4] <= '9'
		for i := range len(s) {
			ok = ok && idchar(s[i])
		}
		if ok && !contains(out, s) {
			out = append(out, s)
		}
	}
	if len(out) > 0 {
		return out
	}
	for _, s := range tokens(text, "gpt-") {
		if s[4] >= '0' && s[4] <= '9' && !strings.HasSuffix(s, ".jpg") && !strings.HasSuffix(s, ".webp") && !strings.HasSuffix(s, ".png") && !strings.Contains(s, ".com") && !strings.Contains(s, "localhost") {
			out = append(out, s)
		}
	}
	return out
}
func ExtractGeminiIDs(text string) []string {
	out := []string{}
	for _, s := range tokens(text, "gemini-") {
		if s[7] >= '0' && s[7] <= '9' && !strings.HasSuffix(s, ".jpg") && !strings.HasSuffix(s, ".webp") && !strings.HasSuffix(s, ".png") && !strings.Contains(s, ".com") {
			out = append(out, s)
		}
	}
	return out
}
func ParseAGYOutput(text string) []Pair {
	out := []Pair{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		id, label, ok := strings.Cut(line, "\t")
		if !ok {
			id, label, ok = strings.Cut(line, "  ")
		}
		if !ok {
			id = line
			label = ""
		}
		id = strings.TrimSpace(id)
		label = strings.TrimSpace(label)
		valid := id != ""
		for i := range len(id) {
			valid = valid && idchar(id[i])
		}
		if !valid {
			continue
		}
		if label == "" {
			label = id
		}
		found := false
		for _, p := range out {
			found = found || p.ID == id
		}
		if !found {
			out = append(out, Pair{id, label})
		}
	}
	return out
}
func ParseModelsDev(v any, provider string) []Pair {
	key, family := "", ""
	switch provider {
	case "claude":
		key, family = "anthropic", "claude-"
	case "codex":
		key, family = "openai", "gpt-"
	case "agy":
		key, family = "google", "gemini-"
	default:
		return []Pair{}
	}
	obj, ok := v.(*orderedjson.Object)
	if !ok {
		return []Pair{}
	}
	p, _ := obj.Get(key)
	po, ok := p.(*orderedjson.Object)
	if !ok {
		return []Pair{}
	}
	m, _ := po.Get("models")
	models, ok := m.(*orderedjson.Object)
	if !ok {
		return []Pair{}
	}
	out := []Pair{}
	models.Range(func(id string, v any) bool {
		if strings.HasPrefix(id, family) {
			label := id
			if o, ok := v.(*orderedjson.Object); ok {
				x, _ := o.Get("name")
				if s, ok := x.(string); ok {
					label = s
				}
			}
			out = append(out, Pair{id, label})
		}
		return true
	})
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}
