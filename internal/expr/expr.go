// Package expr implements Otto's bounded, pure workflow expression grammar.
// It evaluates JSON values only: no filesystem, process, network or host eval.
package expr

import (
	"encoding/json"
	"fmt"
	"math"
	"otto/internal/orderedjson"
	"otto/internal/rustdebug"
	"otto/internal/rustfloat"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

type ErrorKind uint8

const (
	ParseError ErrorKind = iota
	EvalError
)

type Error struct {
	Kind    ErrorKind
	Message string
}

func (e *Error) Error() string {
	kind := "parse"
	if e.Kind == EvalError {
		kind = "eval"
	}
	return "expr " + kind + " error: " + e.Message
}
func parseError(s string) error { return &Error{Kind: ParseError, Message: s} }
func evalError(s string) error  { return &Error{Kind: EvalError, Message: s} }

func Validate(source string) error { _, e := parse(source); return e }
func Eval(source string, context json.RawMessage) (json.RawMessage, error) {
	a, e := parse(source)
	if e != nil {
		return nil, e
	}
	ctx, e := decode(context)
	if e != nil {
		return nil, e
	}
	v, e := evaluate(a, ctx)
	if e != nil {
		return nil, e
	}
	return orderedjson.Marshal(v)
}
func EvalBool(source string, context json.RawMessage) bool {
	v, e := Eval(source, context)
	return e == nil && Truthy(v)
}
func Truthy(raw json.RawMessage) bool { v, e := decode(raw); return e == nil && truthy(v) }
func decode(raw []byte) (any, error) {
	if len(raw) == 0 {
		raw = []byte("null")
	}
	return orderedjson.Decode(raw)
}
func RenderTemplate(template string, context json.RawMessage) string {
	ctx, e := decode(context)
	if e != nil {
		return template
	}
	var out strings.Builder
	for i := 0; i < len(template); {
		if strings.HasPrefix(template[i:], "{{") {
			if close := strings.Index(template[i+2:], "}}"); close >= 0 {
				a, e := parse(strings.TrimSpace(template[i+2 : i+2+close]))
				if e == nil {
					if v, e := evaluate(a, ctx); e == nil {
						out.WriteString(stringify(v))
					}
				}
				i += 2 + close + 2
				continue
			}
		}
		// Delimiter bytes are ASCII; copying an unchanged byte also preserves UTF-8.
		out.WriteByte(template[i])
		i++
	}
	return out.String()
}

type token struct {
	kind, text string
	number     float64
	integer    bool
}

func lex(src string) ([]token, error) {
	r := []rune(src)
	out := []token{}
	for i := 0; i < len(r); {
		c := r[i]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			i++
			continue
		}
		if strings.ContainsRune("()[],.+-*/%", c) {
			out = append(out, token{kind: string(c)})
			i++
			continue
		}
		if strings.ContainsRune("=!<>&|", c) {
			if i+1 < len(r) {
				pair := string(r[i : i+2])
				if pair == "==" || pair == "!=" || pair == "<=" || pair == ">=" || pair == "&&" || pair == "||" {
					out = append(out, token{kind: pair})
					i += 2
					continue
				}
			}
			if c == '=' || c == '&' || c == '|' {
				return nil, parseError(fmt.Sprintf("'%c' must be '%c%c'", c, c, c))
			}
			out = append(out, token{kind: string(c)})
			i++
			continue
		}
		if c == '\'' || c == '"' {
			quote := c
			i++
			var s strings.Builder
			closed := false
			for i < len(r) {
				d := r[i]
				if d == '\\' && i+1 < len(r) {
					n := r[i+1]
					switch n {
					case 'n':
						n = '\n'
					case 't':
						n = '\t'
					case 'r':
						n = '\r'
					}
					s.WriteRune(n)
					i += 2
					continue
				}
				if d == quote {
					closed = true
					i++
					break
				}
				s.WriteRune(d)
				i++
			}
			if !closed {
				return nil, parseError("unterminated string")
			}
			out = append(out, token{kind: "str", text: s.String()})
			continue
		}
		if c >= '0' && c <= '9' {
			start := i
			integer := true
			for i < len(r) && ((r[i] >= '0' && r[i] <= '9') || r[i] == '.') {
				if r[i] == '.' {
					integer = false
				}
				i++
			}
			literal := string(r[start:i])
			v, ok := rustfloat.Parse(literal)
			if !ok {
				return nil, parseError("bad number '" + literal + "'")
			}
			out = append(out, token{kind: "num", number: v, integer: integer})
			continue
		}
		if alphabetic(c) || c == '_' {
			start := i
			for i < len(r) && (alphabetic(r[i]) || unicode.IsNumber(r[i]) || r[i] == '_') {
				i++
			}
			word := string(r[start:i])
			kind := "ident"
			switch word {
			case "true", "false", "null", "contains", "in":
				kind = word
			}
			out = append(out, token{kind: kind, text: word})
			continue
		}
		return nil, parseError(fmt.Sprintf("unexpected character '%c'", c))
	}
	return out, nil
}
func alphabetic(r rune) bool { return unicode.IsLetter(r) || unicode.Is(unicode.Other_Alphabetic, r) }

type segment struct {
	key   *string
	index *ast
}
type ast struct {
	kind, op, name string
	literal        any
	left, right    *ast
	args           []*ast
	segments       []segment
}
type parser struct {
	tokens          []token
	pos, depth, ops int
}

func parse(src string) (*ast, error) {
	t, e := lex(src)
	if e != nil {
		return nil, e
	}
	p := parser{tokens: t}
	a, e := p.binary(0)
	if e != nil {
		return nil, e
	}
	if p.pos != len(t) {
		return nil, parseError(fmt.Sprintf("trailing tokens after expression (%d left)", len(t)-p.pos))
	}
	return a, nil
}

var precedences = []map[string]bool{{"||": true}, {"&&": true}, {"==": true, "!=": true}, {"<": true, "<=": true, ">": true, ">=": true}, {"contains": true, "in": true}, {"+": true, "-": true}, {"*": true, "/": true, "%": true}}

func (p *parser) peek() string {
	if p.pos >= len(p.tokens) {
		return ""
	}
	return p.tokens[p.pos].kind
}
func (p *parser) eat(kind string) bool {
	if p.peek() != kind {
		return false
	}
	p.pos++
	return true
}
func (p *parser) binary(level int) (*ast, error) {
	if level == len(precedences) {
		return p.unary()
	}
	left, e := p.binary(level + 1)
	if e != nil {
		return nil, e
	}
	for precedences[level][p.peek()] {
		op := p.peek()
		p.pos++
		p.ops++
		if p.ops > 1024 {
			return nil, parseError("expression is too long")
		}
		right, e := p.binary(level + 1)
		if e != nil {
			return nil, e
		}
		left = &ast{kind: "binary", op: op, left: left, right: right}
	}
	return left, nil
}
func (p *parser) nested(unary bool) (*ast, error) {
	p.depth++
	if p.depth > 64 {
		return nil, parseError("expression nests too deeply")
	}
	defer func() { p.depth-- }()
	if unary {
		return p.unary()
	}
	return p.binary(0)
}
func (p *parser) unary() (*ast, error) {
	if p.peek() == "!" || p.peek() == "-" {
		op := p.peek()
		p.pos++
		inner, e := p.nested(true)
		if e != nil {
			return nil, e
		}
		return &ast{kind: "unary", op: op, left: inner}, nil
	}
	return p.primary()
}
func (p *parser) primary() (*ast, error) {
	if p.pos >= len(p.tokens) {
		return nil, parseError("unexpected token None")
	}
	t := p.tokens[p.pos]
	p.pos++
	switch t.kind {
	case "num":
		return &ast{kind: "literal", literal: numberValue(t.number, t.integer)}, nil
	case "str":
		return &ast{kind: "literal", literal: t.text}, nil
	case "true", "false":
		return &ast{kind: "literal", literal: t.kind == "true"}, nil
	case "null":
		return &ast{kind: "literal"}, nil
	case "(":
		a, e := p.nested(false)
		if e != nil {
			return nil, e
		}
		if !p.eat(")") {
			return nil, parseError("expected ')'")
		}
		return a, nil
	case "ident":
		if p.eat("(") {
			args := []*ast{}
			if p.peek() != ")" {
				for {
					a, e := p.nested(false)
					if e != nil {
						return nil, e
					}
					args = append(args, a)
					if !p.eat(",") {
						break
					}
				}
			}
			if !p.eat(")") {
				return nil, parseError("expected ')' after args")
			}
			return &ast{kind: "call", name: t.text, args: args}, nil
		}
		name := t.text
		segments := []segment{{key: &name}}
		for {
			if p.eat(".") {
				kind := p.peek()
				if kind != "ident" && kind != "in" && kind != "contains" {
					if p.pos < len(p.tokens) {
						p.pos++
					}
					return nil, parseError("expected key after '.'")
				}
				key := p.tokens[p.pos].text
				p.pos++
				segments = append(segments, segment{key: &key})
			} else if p.eat("[") {
				index, e := p.nested(false)
				if e != nil {
					return nil, e
				}
				if !p.eat("]") {
					return nil, parseError("expected ']'")
				}
				segments = append(segments, segment{index: index})
			} else {
				break
			}
		}
		return &ast{kind: "path", segments: segments}, nil
	default:
		return nil, parseError("unexpected token Some(" + debugToken(t) + ")")
	}
}
func debugToken(t token) string {
	names := map[string]string{"(": "LParen", ")": "RParen", "[": "LBracket", "]": "RBracket", ",": "Comma", ".": "Dot", "+": "Plus", "-": "Minus", "*": "Star", "/": "Slash", "%": "Percent", "==": "EqEq", "!=": "NotEq", "<": "Lt", "<=": "Le", ">": "Gt", ">=": "Ge", "&&": "AndAnd", "||": "OrOr", "!": "Bang", "true": "True", "false": "False", "null": "Null", "in": "In", "contains": "Contains"}
	if s, ok := names[t.kind]; ok {
		return s
	}
	if t.kind == "str" {
		return "Str(" + rustdebug.Quote(t.text) + ")"
	}
	if t.kind == "ident" {
		return "Ident(" + rustdebug.Quote(t.text) + ")"
	}
	return fmt.Sprintf("Num(%v, %t)", t.number, t.integer)
}

func numberValue(n float64, integer bool) any {
	if integer && math.Trunc(n) == n && math.Abs(n) < 9.007e15 {
		return int64(n)
	}
	if math.IsNaN(n) || math.IsInf(n, 0) {
		return nil
	}
	return n
}
func asFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case json.Number:
		f, e := strconv.ParseFloat(string(n), 64)
		return f, e == nil
	case int64:
		return float64(n), true
	case uint64:
		return float64(n), true
	case float64:
		return n, true
	}
	return 0, false
}
func integer(v any) bool {
	switch n := v.(type) {
	case int64, uint64:
		return true
	case json.Number:
		return !strings.ContainsAny(string(n), ".eE")
	}
	return false
}
func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case []any:
		return len(x) > 0
	case *orderedjson.Object:
		return x.Len() > 0
	default:
		n, ok := asFloat(v)
		return ok && n != 0
	}
}
func stringify(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	if v == nil {
		return ""
	}
	b, e := orderedjson.Marshal(v)
	if e != nil {
		return ""
	}
	return string(b)
}
func evaluate(a *ast, ctx any) (any, error) {
	switch a.kind {
	case "literal":
		return a.literal, nil
	case "path":
		cur := ctx
		for _, s := range a.segments {
			if s.key != nil {
				o, ok := cur.(*orderedjson.Object)
				if !ok {
					return nil, nil
				}
				cur, _ = o.Get(*s.key)
				continue
			}
			idx, e := evaluate(s.index, ctx)
			if e != nil {
				return nil, e
			}
			switch x := cur.(type) {
			case []any:
				if !integer(idx) {
					return nil, nil
				}
				n, ok := asFloat(idx)
				if !ok || n < 0 || n >= float64(len(x)) {
					return nil, nil
				}
				cur = x[int(n)]
			case *orderedjson.Object:
				key, ok := idx.(string)
				if !ok {
					return nil, nil
				}
				cur, _ = x.Get(key)
			default:
				return nil, nil
			}
		}
		return cur, nil
	case "unary":
		v, e := evaluate(a.left, ctx)
		if e != nil {
			return nil, e
		}
		if a.op == "!" {
			return !truthy(v), nil
		}
		n, ok := asFloat(v)
		if !ok {
			return nil, evalError("unary '-' on non-number")
		}
		return numberValue(-n, integer(v)), nil
	case "binary":
		return binary(a, ctx)
	case "call":
		return call(a, ctx)
	}
	panic("invalid expression AST")
}
func binary(a *ast, ctx any) (any, error) {
	x, e := evaluate(a.left, ctx)
	if e != nil {
		return nil, e
	}
	if a.op == "&&" && !truthy(x) {
		return false, nil
	}
	if a.op == "||" && truthy(x) {
		return true, nil
	}
	y, e := evaluate(a.right, ctx)
	if e != nil {
		return nil, e
	}
	switch a.op {
	case "&&", "||":
		return truthy(y), nil
	case "==":
		return equal(x, y, true), nil
	case "!=":
		return !equal(x, y, true), nil
	case "contains":
		return contains(x, y), nil
	case "in":
		return contains(y, x), nil
	case "<", "<=", ">", ">=":
		cmp := 0
		xf, xok := asFloat(x)
		yf, yok := asFloat(y)
		if xok && yok {
			if math.IsNaN(xf) || math.IsNaN(yf) {
				return nil, evalError("NaN comparison")
			}
			if xf < yf {
				cmp = -1
			} else if xf > yf {
				cmp = 1
			}
		} else {
			xs, xok := x.(string)
			ys, yok := y.(string)
			if !xok || !yok {
				return nil, evalError("cannot order these values")
			}
			cmp = strings.Compare(xs, ys)
		}
		switch a.op {
		case "<":
			return cmp < 0, nil
		case "<=":
			return cmp <= 0, nil
		case ">":
			return cmp > 0, nil
		default:
			return cmp >= 0, nil
		}
	case "+":
		_, xs := x.(string)
		_, ys := y.(string)
		if xs || ys {
			return stringify(x) + stringify(y), nil
		}
	}
	yf, yok := asFloat(y)
	if a.op == "/" || a.op == "%" {
		if !yok {
			return nil, evalError("'" + a.op + "' on non-number")
		}
		if yf == 0 {
			if a.op == "/" {
				return nil, evalError("division by zero")
			}
			return nil, evalError("modulo by zero")
		}
	}
	xf, xok := asFloat(x)
	if !xok || !yok {
		return nil, evalError("arithmetic on non-number")
	}
	var out float64
	switch a.op {
	case "+":
		out = xf + yf
	case "-":
		out = xf - yf
	case "*":
		out = xf * yf
	case "/":
		out = xf / yf
	case "%":
		out = math.Mod(xf, yf)
	}
	return numberValue(out, integer(x) && integer(y)), nil
}

// Only top-level numeric comparison coerces integer and float. Nested values
// use serde_json::Value equality, preserving numeric kinds inside containers.
func equal(x, y any, coerce bool) bool {
	xf, xok := asFloat(x)
	yf, yok := asFloat(y)
	if xok || yok {
		if !coerce && xok && yok && integer(x) && integer(y) {
			return integerText(x) == integerText(y)
		}
		return xok && yok && (coerce || integer(x) == integer(y)) && xf == yf
	}
	switch a := x.(type) {
	case nil:
		return y == nil
	case bool:
		b, ok := y.(bool)
		return ok && a == b
	case string:
		b, ok := y.(string)
		return ok && a == b
	case []any:
		b, ok := y.([]any)
		if !ok || len(a) != len(b) {
			return false
		}
		for i, v := range a {
			if !equal(v, b[i], false) {
				return false
			}
		}
		return true
	case *orderedjson.Object:
		b, ok := y.(*orderedjson.Object)
		if !ok || a.Len() != b.Len() {
			return false
		}
		same := true
		a.Range(func(k string, v any) bool { w, ok := b.Get(k); same = ok && equal(v, w, false); return same })
		return same
	}
	return false
}
func integerText(value any) string {
	switch n := value.(type) {
	case json.Number:
		return string(n)
	case int64:
		return strconv.FormatInt(n, 10)
	case uint64:
		return strconv.FormatUint(n, 10)
	}
	panic("non-integer in integer comparison")
}
func contains(hay, needle any) bool {
	switch h := hay.(type) {
	case string:
		return strings.Contains(h, stringify(needle))
	case []any:
		for _, v := range h {
			if equal(v, needle, true) {
				return true
			}
		}
	case *orderedjson.Object:
		if key, ok := needle.(string); ok {
			_, exists := h.Get(key)
			return exists
		}
	}
	return false
}
func coerceFloat(v any) (float64, bool) {
	if n, ok := asFloat(v); ok {
		return n, true
	}
	if s, ok := v.(string); ok {
		return rustfloat.Parse(strings.TrimSpace(s))
	}
	if b, ok := v.(bool); ok {
		if b {
			return 1, true
		}
		return 0, true
	}
	return 0, false
}
func call(a *ast, ctx any) (any, error) {
	args := []any{}
	for _, arg := range a.args {
		v, e := evaluate(arg, ctx)
		if e != nil {
			return nil, e
		}
		args = append(args, v)
	}
	count := 1
	switch a.name {
	case "default":
		count = 2
	case "len", "lower", "upper", "has", "not", "bool", "int", "float", "str":
	default:
		return nil, evalError("unknown function '" + a.name + "'")
	}
	if len(args) != count {
		return nil, evalError(fmt.Sprintf("%s() expects %d arg(s), got %d", a.name, count, len(args)))
	}
	v := args[0]
	switch a.name {
	case "len":
		switch x := v.(type) {
		case string:
			return uint64(len([]rune(x))), nil
		case []any:
			return uint64(len(x)), nil
		case *orderedjson.Object:
			return uint64(x.Len()), nil
		}
		return nil, evalError("len() expects string/array/object")
	case "lower":
		return cases.Lower(language.Und).String(stringify(v)), nil
	case "upper":
		return cases.Upper(language.Und).String(stringify(v)), nil
	case "default":
		if v == nil {
			return args[1], nil
		}
		return v, nil
	case "has":
		return v != nil, nil
	case "not":
		return !truthy(v), nil
	case "bool":
		return truthy(v), nil
	case "str":
		return stringify(v), nil
	case "int", "float":
		n, ok := coerceFloat(v)
		if !ok {
			return nil, evalError(a.name + "() bad arg")
		}
		if a.name == "float" {
			return numberValue(n, false), nil
		}
		if math.IsNaN(n) {
			return int64(0), nil
		}
		if n >= float64(math.MaxInt64) {
			return int64(math.MaxInt64), nil
		}
		if n <= float64(math.MinInt64) {
			return int64(math.MinInt64), nil
		}
		return int64(math.Trunc(n)), nil
	}
	panic("unreachable expression function")
}
