package serdejson

import "encoding/json"

// ParseStringMap matches serde_json::<BTreeMap<String,String>>. Unlike struct
// fields, duplicate map keys are allowed and the last valid value wins. Each
// encountered value must deserialize before a later duplicate can replace it.
func ParseStringMap(raw []byte) (map[string]string, error) {
	p := &parser{b: raw}
	out := map[string]string{}
	if p.peek() != '{' {
		actual, e := p.unexpected("")
		if e != nil {
			return nil, e
		}
		return nil, p.err(422, "", "invalid type: "+actual+", expected a map", p.i)
	}
	p.i++
	if p.peek() == '}' {
		p.i++
		if p.peek() != 0 || p.i != len(p.b) {
			return nil, p.err(400, "", "trailing characters", p.i+1)
		}
		return out, nil
	}
	for {
		if p.peek() != '"' {
			if p.peek() == 0 {
				return nil, p.eof("", "an object")
			}
			return nil, p.err(400, "", "key must be a string", p.i+1)
		}
		key, e := p.str("", true)
		if e != nil {
			return nil, e
		}
		if p.peek() != ':' {
			if p.peek() == 0 {
				return nil, p.eof("", "an object")
			}
			return nil, p.err(400, "", "expected `:`", p.i+1)
		}
		p.i++
		p.space()
		start := p.i
		if e = p.typed(Field{Kind: String}, ""); e != nil {
			return nil, e
		}
		var value string
		_ = json.Unmarshal(raw[start:p.i], &value)
		out[key] = value
		c := p.peek()
		if c == '}' {
			p.i++
			break
		}
		if c == 0 {
			return nil, p.eof("", "an object")
		}
		if c != ',' {
			return nil, p.err(400, "", "expected `,` or `}`", p.i+1)
		}
		p.i++
		if p.peek() == '}' {
			return nil, p.err(400, "", "trailing comma", p.i+1)
		}
	}
	if p.peek() != 0 || p.i != len(p.b) {
		return nil, p.err(400, "", "trailing characters", p.i+1)
	}
	return out, nil
}
func ValidateStringMap(raw []byte) error { _, e := ParseStringMap(raw); return e }

// ParseValue enforces serde_json::Value string/numeric/recursion rules; this is
// distinct from unknown struct fields, which intentionally use IgnoredAny.
func ParseValue(raw []byte) (json.RawMessage, error) {
	p := &parser{b: raw}
	if e := p.any("", false); e != nil {
		return nil, e
	}
	if p.peek() != 0 || p.i != len(p.b) {
		return nil, p.err(400, "", "trailing characters", p.i+1)
	}
	return append(json.RawMessage(nil), raw...), nil
}
