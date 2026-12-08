package dbviewer

import (
	"fmt"
	"regexp"
	"strings"

	"otto/internal/core"
	"otto/internal/dbdrivers/model"
)

// MultiRunParam uses the editor's placeholder types; the HTTP decoder supplies
// source defaults (string and escape=true) before constructing this value.
type MultiRunParam struct {
	Name   string   `json:"name"`
	Values []string `json:"values"`
	Type   string   `json:"type"`
	Escape bool     `json:"escape"`
}
type ParamValue struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}
type multiRunPlaceholder struct {
	name       string
	start, end int
}

func multiRunWord(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_'
}
func multiRunIdent(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_' }
func multiRunIdentEnd(s string, i int) int {
	for i < len(s) && multiRunWord(s[i]) {
		i++
	}
	return i
}
func validMultiRunName(s string) bool {
	return len(s) > 0 && multiRunIdent(s[0]) && multiRunIdentEnd(s, 0) == len(s)
}

// This is source params.rs's byte mask, not an authorization lexer. Postgres
// differs in nested comments, E-string escaping, dollar bodies and # operators.
func multiRunCodeMask(s string, engine model.Engine) []bool {
	n := len(s)
	mask := make([]bool, n)
	for i := range mask {
		mask[i] = true
	}
	off := func(a, b int) {
		for j := a; j < min(b, n); j++ {
			mask[j] = false
		}
	}
	pg := engine == model.Postgres
	for i := 0; i < n; {
		c := s[i]
		if (c == '-' && i+1 < n && s[i+1] == '-') || (!pg && c == '#') {
			j := i
			for j < n && s[j] != '\n' {
				j++
			}
			off(i, j)
			i = j
			continue
		}
		if c == '/' && i+1 < n && s[i+1] == '*' {
			j, depth := i+2, 1
			for j < n && depth > 0 {
				if pg && j+1 < n && s[j] == '/' && s[j+1] == '*' {
					depth++
					j += 2
				} else if j+1 < n && s[j] == '*' && s[j+1] == '/' {
					depth--
					j += 2
				} else {
					j++
				}
			}
			off(i, j)
			i = min(j, n)
			continue
		}
		if c == '\'' || c == '"' || (!pg && engine != model.Redis && c == '`') {
			escape := !pg
			if pg && c == '\'' && i > 0 && (s[i-1] == 'E' || s[i-1] == 'e') && (i < 2 || !multiRunWord(s[i-2])) {
				escape = true
			}
			j := i + 1
			for j < n {
				if escape && s[j] == '\\' {
					j += 2
					continue
				}
				if s[j] == c {
					if j+1 < n && s[j+1] == c {
						j += 2
						continue
					}
					j++
					break
				}
				j++
			}
			off(i, j)
			i = min(j, n)
			continue
		}
		if pg && c == '$' && (i == 0 || (!multiRunWord(s[i-1]) && s[i-1] != '$')) {
			j := i + 1
			for j < n && (multiRunIdent(s[j]) || (j > i+1 && s[j] >= '0' && s[j] <= '9')) {
				j++
			}
			if j < n && s[j] == '$' {
				delimiter := s[i : j+1]
				end := n
				if k := strings.Index(s[j+1:], delimiter); k >= 0 {
					end = j + 1 + k + len(delimiter)
				}
				off(i, end)
				i = end
				continue
			}
		}
		i++
	}
	return mask
}
func findMultiRunPlaceholders(s string, engine model.Engine) []multiRunPlaceholder {
	mask := multiRunCodeMask(s, engine)
	out := []multiRunPlaceholder{}
	n := len(s)
	for i := 0; i < n; {
		if !mask[i] {
			i++
			continue
		}
		if s[i] == ':' && i+1 < n && multiRunIdent(s[i+1]) {
			prev := byte(0)
			if i > 0 {
				prev = s[i-1]
			}
			end := multiRunIdentEnd(s, i+1)
			if !multiRunWord(prev) && prev != ':' && prev != '}' {
				out = append(out, multiRunPlaceholder{s[i+1 : end], i, end})
				i = end
				continue
			}
		} else if s[i] == '{' && engine != model.Redis {
			if i+2 < n && s[i+1] == '{' && multiRunIdent(s[i+2]) {
				end := multiRunIdentEnd(s, i+2)
				if end+1 < n && s[end] == '}' && s[end+1] == '}' {
					out = append(out, multiRunPlaceholder{s[i+2 : end], i, end + 2})
					i = end + 2
					continue
				}
			} else if i+1 < n && multiRunIdent(s[i+1]) && (i == 0 || s[i-1] != '{') {
				end := multiRunIdentEnd(s, i+1)
				if end < n && s[end] == '}' {
					out = append(out, multiRunPlaceholder{s[i+1 : end], i, end + 1})
					i = end + 1
					continue
				}
			}
		}
		i++
	}
	return out
}
func MultiRunPlaceholderNames(sql string, engine model.Engine) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, p := range findMultiRunPlaceholders(sql, engine) {
		if !seen[p.name] {
			out = append(out, p.name)
			seen[p.name] = true
		}
	}
	return out
}
func SubstituteMultiRun(sql string, engine model.Engine, rendered map[string]string) string {
	hits := findMultiRunPlaceholders(sql, engine)
	for i := len(hits) - 1; i >= 0; i-- {
		p := hits[i]
		if value, ok := rendered[p.name]; ok {
			sql = sql[:p.start] + value + sql[p.end:]
		}
	}
	return sql
}

var multiRunNumber = regexp.MustCompile(`^[+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][+-]?[0-9]+)?$`)

func RenderMultiRunValue(name, value, kind string, escape bool, engine model.Engine) (string, error) {
	switch kind {
	case "raw":
		return value, nil
	case "number":
		trimmed := strings.TrimSpace(value)
		if multiRunNumber.MatchString(trimmed) {
			return trimmed, nil
		}
		return "", core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("parameter `%s`: `%s` is not a number (use type `string` or `raw`)", name, multiRunClip(value, 40))}
	case "", "string":
		quote := "'"
		inner := value
		switch engine {
		case model.Mysql, model.Clickhouse:
			if escape {
				inner = strings.ReplaceAll(strings.ReplaceAll(inner, `\`, `\\`), `'`, `''`)
			}
		case model.Postgres:
			if escape {
				inner = strings.ReplaceAll(inner, `'`, `''`)
			}
		case model.Mongodb:
			if escape {
				var out strings.Builder
				_ = appendFingerprintJSON(&out, value)
				return out.String(), nil
			}
			quote = `"`
		case model.Redis:
			quote = `"`
			if escape {
				inner = strings.ReplaceAll(strings.ReplaceAll(inner, `\`, `\\`), `"`, `\"`)
			}
		default:
			return "", core.Error{Kind: core.Invalid, Detail: "unknown database engine"}
		}
		return quote + inner + quote, nil
	default:
		return "", core.Error{Kind: core.Invalid, Detail: "invalid parameter type"}
	}
}
func multiRunClip(s string, limit int) string {
	flat := strings.Join(strings.Fields(s), " ")
	runes := []rune(flat)
	if len(runes) > limit {
		return string(runes[:limit]) + "…"
	}
	return flat
}
func ExpandMultiRunValues(params []MultiRunParam) ([][]ParamValue, error) {
	seen := map[string]bool{}
	invalid := func(detail string) ([][]ParamValue, error) {
		return nil, core.Error{Kind: core.Invalid, Detail: detail}
	}
	for _, p := range params {
		if !validMultiRunName(p.Name) {
			return invalid(fmt.Sprintf("parameter name `%s` is not a valid placeholder name", multiRunClip(p.Name, 40)))
		}
		if seen[p.Name] {
			return invalid(fmt.Sprintf("parameter `%s` is listed twice", p.Name))
		}
		seen[p.Name] = true
		if len(p.Values) == 0 {
			return invalid(fmt.Sprintf("parameter `%s` has no values", p.Name))
		}
		if len(p.Values) > 200 {
			return invalid(fmt.Sprintf("parameter `%s` has %d values (max 200)", p.Name, len(p.Values)))
		}
	}
	combos := [][]ParamValue{{}}
	for _, p := range params {
		next := make([][]ParamValue, 0, min(201, len(combos)*len(p.Values)))
		for _, combo := range combos {
			for _, v := range p.Values {
				c := make([]ParamValue, len(combo), len(combo)+1)
				copy(c, combo)
				c = append(c, ParamValue{Name: p.Name, Value: v})
				next = append(next, c)
				if len(next) > 200 {
					return invalid("the parameter values expand to more than 200 runs")
				}
			}
		}
		combos = next
	}
	return combos, nil
}
func MultiRunValuesLabel(values []ParamValue) string {
	parts := make([]string, len(values))
	for i, v := range values {
		parts[i] = v.Name + "=" + multiRunClip(v.Value, 32)
	}
	return strings.Join(parts, ", ")
}
