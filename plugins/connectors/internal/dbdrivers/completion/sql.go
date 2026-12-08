// Package completion implements cheap editor context analysis, never SQL safety
// classification. Native execution authorization is a separate AST/native gate.
package completion

import (
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"sort"
	"strings"
	"unicode"
)

const MaxItems = 1500

func TypedWord(prefix string) string {
	r := []rune(prefix)
	i := len(r)
	for i > 0 && (unicode.IsLetter(r[i-1]) || unicode.IsNumber(r[i-1]) || r[i-1] == '_' || r[i-1] == '$') {
		i--
	}
	return strings.ToLower(string(r[i:]))
}
func FuzzyContains(label, word string) bool {
	w := []rune(word)
	i := 0
	for _, c := range strings.ToLower(label) {
		if i < len(w) && w[i] == c {
			i++
		}
	}
	return i == len(w)
}
func Finalize(r *model.CompletionResponse, prefix string) {
	word := TypedWord(prefix)
	if word != "" {
		kept := r.Items[:0]
		for _, i := range r.Items {
			if FuzzyContains(i.Label, word) {
				kept = append(kept, i)
			}
		}
		r.Items = kept
	}
	if len(r.Items) <= MaxItems {
		return
	}
	score := func(i model.CompletionItem) int32 {
		if i.Score != nil {
			return *i.Score
		}
		return 0
	}
	starts := func(s string) bool {
		return word != "" && len(s) >= len(word) && strings.EqualFold(s[:len(word)], word)
	}
	sort.SliceStable(r.Items, func(i, j int) bool {
		a, b := r.Items[i], r.Items[j]
		if score(a) != score(b) {
			return score(a) > score(b)
		}
		if starts(a.Label) != starts(b.Label) {
			return starts(a.Label)
		}
		return len(a.Label) < len(b.Label)
	})
	r.Items = r.Items[:MaxItems]
	r.Truncated = true
}

type SQLExpect uint8

const (
	ExpectAny SQLExpect = iota
	ExpectTable
	ExpectColumn
	ExpectRoutine
)

type TableRef struct {
	Name  string
	Alias *string
}
type SQLContext struct {
	Expect    SQLExpect
	Qualifier string
	Functions bool
	Tables    []TableRef
}
type token struct {
	word       string
	punct      byte
	start, end int
}

func ident(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '$'
}
func skipQuoted(s string, i int, q byte, doubled bool) int {
	i++
	for i < len(s) {
		if s[i] == '\\' {
			i += 2
			continue
		}
		if s[i] == q {
			if doubled && i+1 < len(s) && s[i+1] == q {
				i += 2
				continue
			}
			return i + 1
		}
		i++
	}
	return min(i, len(s))
}
func tokens(s string) []token {
	out := []token{}
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == ' ' || c == '\t' || c == '\r' || c == '\n':
			i++
		case strings.HasPrefix(s[i:], "--") || c == '#':
			for i < len(s) && s[i] != '\n' {
				i++
			}
		case strings.HasPrefix(s[i:], "/*"):
			i += 2
			for i < len(s) && !strings.HasPrefix(s[i:], "*/") {
				i++
			}
			i = min(i+2, len(s))
		case c == '\'':
			i = skipQuoted(s, i, c, true)
		case c == '`' || c == '"':
			start := i
			i++
			from := i
			for i < len(s) && s[i] != c {
				i++
			}
			word := s[from:i]
			i = min(i+1, len(s))
			out = append(out, token{word: word, start: start, end: i})
		case ident(c):
			start := i
			for i < len(s) && ident(s[i]) {
				i++
			}
			out = append(out, token{word: s[start:i], start: start, end: i})
		default:
			out = append(out, token{punct: c, start: i, end: i + 1})
			i++
		}
	}
	return out
}
func CurrentStatement(prefix string) string {
	last := 0
	for _, t := range tokens(prefix) {
		if t.punct == ';' {
			last = t.end
		}
	}
	return prefix[last:]
}
func firstStatement(s string) string {
	for _, t := range tokens(s) {
		if t.punct == ';' {
			return s[:t.start]
		}
	}
	return s
}
func clause(w string) (SQLExpect, bool, bool) {
	switch w {
	case "FROM", "JOIN", "INTO", "UPDATE", "TABLE", "DESCRIBE", "DESC":
		return ExpectTable, false, true
	case "CALL", "PROCEDURE":
		return ExpectRoutine, false, true
	case "FUNCTION":
		return ExpectRoutine, true, true
	case "SELECT", "WHERE", "ON", "AND", "OR", "HAVING", "SET", "BY", "USING", "RETURNING":
		return ExpectColumn, false, true
	case "VALUES", "LIMIT", "OFFSET", "INSERT", "DELETE", "GROUP", "ORDER":
		return ExpectAny, false, true
	}
	return ExpectAny, false, false
}
func reserved(w string) bool {
	return strings.Contains("|FROM|JOIN|INNER|LEFT|RIGHT|FULL|CROSS|OUTER|ON|USING|WHERE|GROUP|ORDER|BY|HAVING|LIMIT|OFFSET|UNION|SET|VALUES|SELECT|AS|AND|OR|INTO|STRAIGHT_JOIN|", "|"+strings.ToUpper(w)+"|")
}
func readAlias(t []token, i int) (*string, int) {
	if i < len(t) && strings.EqualFold(t[i].word, "AS") {
		i++
	}
	if i < len(t) && t[i].word != "" && !reserved(t[i].word) {
		v := t[i].word
		return &v, i + 1
	}
	return nil, i
}
func tableRefs(t []token) []TableRef {
	out := []TableRef{}
	for i := 0; i < len(t); {
		word := strings.ToUpper(t[i].word)
		if word != "FROM" && word != "JOIN" && word != "UPDATE" && word != "INTO" {
			i++
			continue
		}
		i++
		for i < len(t) {
			if t[i].punct == '(' {
				depth := 0
				for i < len(t) {
					p := t[i].punct
					i++
					if p == '(' {
						depth++
					}
					if p == ')' {
						depth--
						if depth == 0 {
							break
						}
					}
				}
				a, ni := readAlias(t, i)
				i = ni
				if a != nil {
					out = append(out, TableRef{*a, a})
				}
			} else if t[i].word != "" && !reserved(t[i].word) {
				name := t[i].word
				i++
				for i+1 < len(t) && t[i].punct == '.' && t[i+1].word != "" {
					name = t[i+1].word
					i += 2
				}
				a, ni := readAlias(t, i)
				i = ni
				out = append(out, TableRef{name, a})
			} else {
				break
			}
			if word == "FROM" && i < len(t) && t[i].punct == ',' {
				i++
				continue
			}
			break
		}
	}
	return out
}
func AnalyzeSQL(prefix, suffix string) SQLContext {
	prefix = CurrentStatement(prefix)
	suffix = firstStatement(suffix)
	pt := tokens(prefix)
	ctx := SQLContext{Tables: tableRefs(tokens(prefix + suffix))}
	last := ""
	for _, t := range pt {
		if t.word != "" {
			up := strings.ToUpper(t.word)
			if exp, fn, ok := clause(up); ok {
				ctx.Expect, ctx.Functions, last = exp, fn, up
			}
		} else if t.punct == '(' {
			if last == "INTO" && ctx.Expect == ExpectTable {
				ctx.Expect = ExpectColumn
			} else if ctx.Expect == ExpectRoutine {
				ctx.Expect = ExpectAny
			}
		}
	}
	n := len(pt)
	q := ""
	if n >= 2 && pt[n-1].punct == '.' && pt[n-2].word != "" {
		q = pt[n-2].word
	} else if n >= 3 && pt[n-1].word != "" && pt[n-2].punct == '.' && pt[n-3].word != "" {
		q = pt[n-3].word
	}
	if ctx.Expect == ExpectAny && q != "" {
		ctx.Expect = ExpectColumn
	}
	if ctx.Expect == ExpectColumn {
		ctx.Qualifier = q
	}
	return ctx
}
func item(label string, kind model.CompletionKind, score int32, detail *string) model.CompletionItem {
	return model.CompletionItem{Label: label, Kind: kind, Score: &score, Detail: detail}
}
func RankScore(rank model.Rank) int32 {
	switch rank {
	case model.RankPK:
		return 95
	case model.RankUnique:
		return 85
	case model.RankIndex:
		return 75
	default:
		return 55
	}
}
func rankLabel(rank model.Rank) string {
	switch rank {
	case model.RankPK:
		return "PRIMARY KEY"
	case model.RankUnique:
		return "UNIQUE"
	case model.RankIndex:
		return "INDEX"
	}
	return ""
}
func fieldDetail(f model.FieldSnap) *string {
	label := rankLabel(f.Rank)
	if f.Type != nil {
		if label != "" {
			label = *f.Type + " · " + label
		} else {
			label = *f.Type
		}
	}
	if f.Type == nil && label == "" {
		return nil
	}
	return &label
}

type Function struct{ Name, Signature string }

func pushKeywords(out *[]model.CompletionItem, keywords []string) {
	for _, k := range keywords {
		*out = append(*out, item(k, model.CompletionKeyword, 0, nil))
	}
}
func pushFunctions(out *[]model.CompletionItem, functions []Function) {
	for _, f := range functions {
		d := f.Signature
		*out = append(*out, item(f.Name, model.CompletionFunction, -5, &d))
	}
}
func AssembleSQL(ctx SQLContext, snap *model.SchemaSnapshot, keywords []string, functions []Function) []model.CompletionItem {
	out := []model.CompletionItem{}
	if snap == nil {
		snap = &model.SchemaSnapshot{}
	}
	pushTables := func() {
		for _, o := range snap.Objects {
			k := model.CompletionTable
			if o.Kind == model.ObjView {
				k = model.CompletionView
			}
			out = append(out, item(o.Name, k, 60, nil))
		}
	}
	pushDB := func() {
		for _, db := range snap.Databases {
			out = append(out, item(db, model.CompletionDatabase, -10, nil))
		}
	}
	switch ctx.Expect {
	case ExpectTable:
		pushTables()
		pushDB()
		pushKeywords(&out, keywords)
	case ExpectRoutine:
		for _, r := range snap.Routines {
			if r.IsFunction == ctx.Functions {
				d := "procedure"
				if ctx.Functions {
					d = "function"
				}
				out = append(out, item(r.Name, model.CompletionFunction, 60, &d))
			}
		}
		pushKeywords(&out, keywords)
	case ExpectColumn:
		targets := []string{}
		if ctx.Qualifier != "" {
			name := ctx.Qualifier
			for _, t := range ctx.Tables {
				if strings.EqualFold(t.Name, name) || t.Alias != nil && strings.EqualFold(*t.Alias, name) {
					name = t.Name
					break
				}
			}
			targets = append(targets, name)
		} else {
			for _, t := range ctx.Tables {
				targets = append(targets, t.Name)
			}
		}
		seen := map[string]bool{}
		pushed := false
		for _, name := range targets {
			for _, o := range snap.Objects {
				if strings.EqualFold(name, o.Name) {
					for _, f := range o.Fields {
						k := strings.ToLower(f.Name)
						if !seen[k] {
							seen[k] = true
							out = append(out, item(f.Name, model.CompletionColumn, RankScore(f.Rank), fieldDetail(f)))
							pushed = true
						}
					}
					break
				}
			}
		}
		if !pushed {
			for _, o := range snap.Objects {
				for _, f := range o.Fields {
					k := strings.ToLower(o.Name) + "\x00" + strings.ToLower(f.Name)
					if !seen[k] {
						seen[k] = true
						out = append(out, item(f.Name, model.CompletionColumn, 10, fieldDetail(f)))
					}
				}
			}
		}
		pushFunctions(&out, functions)
		pushKeywords(&out, keywords)
	default:
		pushKeywords(&out, keywords)
		pushFunctions(&out, functions)
		pushTables()
		pushDB()
	}
	return out
}
func AssembleDefault(snap *model.SchemaSnapshot, ctx model.CompletionContext) []model.CompletionItem {
	return AssembleSQL(AnalyzeSQL(ctx.Prefix, ctx.Suffix), snap, nil, nil)
}
