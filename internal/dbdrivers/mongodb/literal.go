package mongodb

// Source: otto-dbviewer/src/drivers/mongo_parse.rs. This is the native
// literal parser, deliberately not a JavaScript evaluator. Unsupported shell
// expressions must go to the real mongosh adapter, never fabricated execution.
import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/v2/bson"
)

type jsonField struct {
	Key   string
	Value any
}
type jsonObject []jsonField

func (o jsonObject) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, f := range o {
		if i > 0 {
			b.WriteByte(',')
		}
		k, _ := rawJSON(f.Key)
		v, e := rawJSON(f.Value)
		if e != nil {
			return nil, e
		}
		b.Write(k)
		b.WriteByte(':')
		b.Write(v)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}
func (o *jsonObject) set(key string, value any) {
	for i := range *o {
		if (*o)[i].Key == key {
			(*o)[i].Value = value
			return
		}
	}
	*o = append(*o, jsonField{key, value})
}

type literalParser struct {
	src                 string
	pos, depth          int
	unterminatedComment bool
}

func parseErr(message string) error { return fmt.Errorf("mongo parse: %s", message) }
func parseValue(input string) (any, error) {
	if !utf8.ValidString(input) {
		return nil, parseErr("invalid UTF-8")
	}
	p := literalParser{src: input}
	value, err := p.value()
	if err != nil {
		return nil, err
	}
	p.trivia()
	if p.unterminatedComment {
		return nil, parseErr("unterminated block comment")
	}
	if p.pos < len(input) {
		return nil, parseErr(fmt.Sprintf("unexpected trailing characters near offset %d", p.pos))
	}
	return value, nil
}
func (p *literalParser) at() byte {
	if p.pos >= len(p.src) {
		return 0
	}
	return p.src[p.pos]
}
func (p *literalParser) trivia() {
	for p.pos < len(p.src) {
		switch {
		case strings.ContainsRune(" \r\n\t", rune(p.at())):
			p.pos++
		case strings.HasPrefix(p.src[p.pos:], "//"):
			for p.pos < len(p.src) && p.at() != '\n' {
				p.pos++
			}
		case strings.HasPrefix(p.src[p.pos:], "/*"):
			p.pos += 2
			i := strings.Index(p.src[p.pos:], "*/")
			if i < 0 {
				p.pos = len(p.src)
				p.unterminatedComment = true
			} else {
				p.pos += i + 2
			}
		default:
			return
		}
	}
}
func (p *literalParser) expect(c byte) error {
	if p.at() == c && p.pos < len(p.src) {
		p.pos++
		return nil
	}
	found := "end of input"
	if p.pos < len(p.src) {
		found = fmt.Sprintf("'%c'", p.at())
	}
	return parseErr(fmt.Sprintf("expected '%c' but found %s", c, found))
}
func identStart(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_' || c == '$'
}
func identContinue(c byte) bool { return identStart(c) || c >= '0' && c <= '9' }
func (p *literalParser) ident() string {
	start := p.pos
	for p.pos < len(p.src) && identContinue(p.at()) {
		p.pos++
	}
	return p.src[start:p.pos]
}
func (p *literalParser) nested(f func() (any, error)) (any, error) {
	if p.depth >= 128 {
		return nil, parseErr("nesting is too deep (more than 128 levels)")
	}
	p.depth++
	defer func() { p.depth-- }()
	return f()
}
func (p *literalParser) value() (any, error) {
	p.trivia()
	if p.pos == len(p.src) {
		return nil, parseErr("unexpected end of input")
	}
	switch c := p.at(); {
	case c == '{':
		return p.nested(p.object)
	case c == '[':
		return p.nested(p.array)
	case c == '\'' || c == '"' || c == '`':
		return p.stringValue()
	case c == '/':
		return p.regex()
	case c == '-' || c == '+' || c == '.' || c >= '0' && c <= '9':
		return p.number()
	case identStart(c):
		name := p.ident()
		switch name {
		case "true":
			return true, nil
		case "false":
			return false, nil
		case "null":
			return nil, nil
		case "undefined", "NaN", "Infinity", "Date":
			return nil, parseErr("this JavaScript value requires mongosh")
		case "new":
			p.trivia()
			if !identStart(p.at()) {
				return nil, parseErr("expected a constructor after 'new'")
			}
			return p.constructor(p.ident())
		}
		p.trivia()
		if p.at() == '(' {
			return p.constructor(name)
		}
		return nil, parseErr(fmt.Sprintf("unexpected identifier '%s' (variables/expressions aren't supported)", name))
	default:
		return nil, parseErr(fmt.Sprintf("unexpected character %q", rune(c)))
	}
}
func (p *literalParser) object() (any, error) {
	p.pos++
	result := jsonObject{}
	for {
		p.trivia()
		if p.at() == '}' {
			p.pos++
			return result, nil
		}
		if p.pos == len(p.src) {
			return nil, parseErr("unterminated object")
		}
		var key string
		var err error
		switch c := p.at(); {
		case c == '\'' || c == '"' || c == '`':
			key, err = p.stringValue()
		case identStart(c):
			key = p.ident()
		case c >= '0' && c <= '9' || c == '-':
			key = p.numberToken()
		default:
			return nil, parseErr("expected object key")
		}
		if err != nil {
			return nil, err
		}
		p.trivia()
		if err = p.expect(':'); err != nil {
			return nil, err
		}
		value, err := p.value()
		if err != nil {
			return nil, err
		}
		result.set(key, value)
		p.trivia()
		switch p.at() {
		case ',':
			p.pos++
		case '}':
			p.pos++
			return result, nil
		default:
			return nil, parseErr("expected ',' or '}' in object")
		}
	}
}
func (p *literalParser) array() (any, error) {
	p.pos++
	result := []any{}
	for {
		p.trivia()
		if p.at() == ']' {
			p.pos++
			return result, nil
		}
		if p.pos == len(p.src) {
			return nil, parseErr("unterminated array")
		}
		value, err := p.value()
		if err != nil {
			return nil, err
		}
		result = append(result, value)
		p.trivia()
		switch p.at() {
		case ',':
			p.pos++
		case ']':
			p.pos++
			return result, nil
		default:
			return nil, parseErr("expected ',' or ']' in array")
		}
	}
}
func (p *literalParser) stringValue() (string, error) {
	quote := p.at()
	p.pos++
	var out strings.Builder
	for p.pos < len(p.src) {
		c := p.at()
		p.pos++
		if c == quote {
			return out.String(), nil
		}
		if c == '\\' {
			if p.pos == len(p.src) {
				return "", parseErr("dangling escape in string")
			}
			e := p.at()
			p.pos++
			switch e {
			case 'n':
				out.WriteByte('\n')
			case 't':
				out.WriteByte('\t')
			case 'r':
				out.WriteByte('\r')
			case 'b':
				out.WriteByte('\b')
			case 'f':
				out.WriteByte('\f')
			case '0':
				out.WriteByte(0)
			case '\n':
			case 'u':
				if len(p.src)-p.pos < 4 {
					return "", parseErr("truncated \\u escape")
				}
				hex := p.src[p.pos : p.pos+4]
				p.pos += 4
				cp, err := strconv.ParseUint(hex, 16, 32)
				if err != nil {
					return "", parseErr("invalid \\u escape")
				}
				if cp >= 0xd800 && cp <= 0xdfff {
					return "", parseErr("surrogate escapes require mongosh")
				}
				out.WriteRune(rune(cp))
			default:
				if e < 128 {
					out.WriteByte(e)
				} else {
					p.pos--
					r, n := utf8.DecodeRuneInString(p.src[p.pos:])
					p.pos += n
					out.WriteRune(r)
				}
			}
		} else if quote == '`' && c == '$' && p.at() == '{' {
			return "", parseErr("template interpolation `${…}` is not supported")
		} else if c < 128 {
			out.WriteByte(c)
		} else {
			p.pos--
			r, n := utf8.DecodeRuneInString(p.src[p.pos:])
			p.pos += n
			out.WriteRune(r)
		}
	}
	return "", parseErr("unterminated string")
}
func (p *literalParser) numberToken() string {
	start := p.pos
	if p.at() == '+' || p.at() == '-' {
		p.pos++
	}
	for p.pos < len(p.src) {
		c := p.at()
		if c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F' || strings.ContainsRune(".eE+-xX", rune(c)) {
			p.pos++
		} else {
			break
		}
	}
	return p.src[start:p.pos]
}
func (p *literalParser) number() (any, error) {
	token := p.numberToken()
	if strings.HasPrefix(token, "0x") || strings.HasPrefix(token, "0X") {
		n, e := strconv.ParseInt(token[2:], 16, 64)
		if e != nil {
			return nil, parseErr(fmt.Sprintf("bad hex number '%s'", token))
		}
		return json.Number(strconv.FormatInt(n, 10)), nil
	}
	if n, e := strconv.ParseInt(token, 10, 64); e == nil {
		return json.Number(strconv.FormatInt(n, 10)), nil
	}
	if n, e := strconv.ParseUint(token, 10, 64); e == nil {
		return json.Number(strconv.FormatUint(n, 10)), nil
	}
	f, e := strconv.ParseFloat(token, 64)
	if e != nil && !math.IsInf(f, 0) {
		return nil, parseErr(fmt.Sprintf("invalid number '%s'", token))
	}
	if math.IsInf(f, 0) || math.IsNaN(f) {
		return nil, parseErr(fmt.Sprintf("number '%s' is not finite", token))
	}
	s := strconv.FormatFloat(f, 'g', -1, 64)
	if !strings.ContainsAny(s, ".eE") {
		s += ".0"
	}
	return json.Number(s), nil
}
func (p *literalParser) constructor(name string) (any, error) {
	return p.nested(func() (any, error) {
		p.trivia()
		if err := p.expect('('); err != nil {
			return nil, err
		}
		args := []any{}
		for {
			p.trivia()
			if p.at() == ')' {
				p.pos++
				break
			}
			if p.pos == len(p.src) {
				return nil, parseErr("unterminated constructor call")
			}
			value, err := p.value()
			if err != nil {
				return nil, err
			}
			args = append(args, value)
			p.trivia()
			if p.at() == ',' {
				p.pos++
			} else if p.at() == ')' {
				p.pos++
				break
			} else {
				return nil, parseErr("expected ',' or ')' in constructor call")
			}
		}
		return buildConstructor(name, args)
	})
}
func buildConstructor(name string, args []any) (any, error) {
	if len(args) > 1 {
		return nil, parseErr("multi-argument constructors require mongosh")
	}
	var first any
	if len(args) > 0 {
		first = args[0]
	}
	sentinel := func(key string, v any) (any, error) { return map[string]any{key: v}, nil }
	switch name {
	case "Date", "ISODate":
		var s string
		if len(args) > 0 && first == nil {
			return nil, parseErr("Date() expects a string or millis number")
		}
		switch v := first.(type) {
		case nil:
			s = time.Now().UTC().Format(time.RFC3339Nano)
		case string:
			s = v
		case json.Number:
			n, e := v.Int64()
			if e != nil {
				return nil, parseErr("Date(millis) must be an integer")
			}
			date := time.UnixMilli(n).UTC()
			if date.Year() < -262143 || date.Year() > 262142 {
				return nil, parseErr("Date(millis) out of range")
			}
			s = date.Format(time.RFC3339Nano)
		default:
			return nil, parseErr("Date() expects a string or millis number")
		}
		return sentinel("$date", s)
	case "ObjectId":
		if len(args) == 0 {
			return sentinel("$oid", bson.NewObjectID().Hex())
		}
		if s, ok := first.(string); ok {
			return sentinel("$oid", s)
		}
		return nil, parseErr("ObjectId() expects a hex string")
	case "NumberLong", "NumberInt", "NumberDecimal":
		var s string
		switch v := first.(type) {
		case string:
			s = v
		case json.Number:
			s = string(v)
		default:
			return nil, parseErr(name + "() expects a number or numeric string")
		}
		key := map[string]string{"NumberLong": "$numberLong", "NumberInt": "$numberInt", "NumberDecimal": "$numberDecimal"}[name]
		return sentinel(key, s)
	case "UUID":
		s, ok := first.(string)
		if !ok {
			return nil, parseErr("UUID() expects a string argument")
		}
		return sentinel("$uuid", s)
	default:
		return nil, parseErr(fmt.Sprintf("unsupported constructor '%s(…)'", name))
	}
}
func (p *literalParser) regex() (any, error) {
	p.pos++
	var pattern strings.Builder
	for {
		if p.pos == len(p.src) || p.at() == '\n' {
			return nil, parseErr("unterminated regex literal")
		}
		c := p.at()
		p.pos++
		if c == '/' {
			break
		}
		if c == '\\' {
			pattern.WriteByte(c)
			if p.pos == len(p.src) {
				return nil, parseErr("dangling escape in regex")
			}
			r, n := utf8.DecodeRuneInString(p.src[p.pos:])
			p.pos += n
			pattern.WriteRune(r)
		} else if c < 128 {
			pattern.WriteByte(c)
		} else {
			p.pos--
			r, n := utf8.DecodeRuneInString(p.src[p.pos:])
			p.pos += n
			pattern.WriteRune(r)
		}
	}
	start := p.pos
	for p.pos < len(p.src) && (p.at() >= 'a' && p.at() <= 'z' || p.at() >= 'A' && p.at() <= 'Z') {
		p.pos++
	}
	return map[string]any{"$regularExpression": map[string]any{"pattern": pattern.String(), "options": p.src[start:p.pos]}}, nil
}
