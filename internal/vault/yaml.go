package vault

import (
	"encoding/json"
	"errors"
	"go.yaml.in/yaml/v3"
	"math"
	"math/big"
	"otto/internal/rustfloat"
	"reflect"
	"strconv"
	"strings"
)

type yamlPair struct{ key, value any }
type yamlMap []yamlPair
type yamlTagged struct {
	tag   string
	value any
}
type yamlNonfinite struct{}

// parseYAML uses only the library's syntax tree. Scalar resolution, merge keys,
// tags and map conversion follow serde_yaml::Value, not Go's default decoder.
func parseYAML(text string) (any, error) {
	var doc yaml.Node
	if e := yaml.Unmarshal([]byte(text), &doc); e != nil {
		return nil, e
	}
	if len(doc.Content) == 0 {
		return nil, nil
	}
	return yamlNode(doc.Content[0], map[*yaml.Node]bool{}, false)
}
func yamlNode(n *yaml.Node, active map[*yaml.Node]bool, untagged bool) (any, error) {
	if n == nil {
		return nil, nil
	}
	if active[n] {
		return nil, errors.New("recursive YAML alias")
	}
	active[n] = true
	defer delete(active, n)
	if n.Kind == yaml.AliasNode {
		return yamlNode(n.Alias, active, false)
	}
	if !untagged && n.Style&yaml.TaggedStyle != 0 && !strings.HasPrefix(n.Tag, "!!") {
		copy := *n
		copy.Style &^= yaml.TaggedStyle
		v, e := yamlNode(&copy, active, true)
		return yamlTagged{n.Tag, v}, e
	}
	switch n.Kind {
	case yaml.MappingNode:
		out := yamlMap{}
		for i := 0; i < len(n.Content); i += 2 {
			k, e := yamlNode(n.Content[i], active, false)
			if e != nil {
				return nil, e
			}
			for _, p := range out {
				if reflect.DeepEqual(p.key, k) {
					return nil, errors.New("duplicate YAML mapping key")
				}
			}
			v, e := yamlNode(n.Content[i+1], active, false)
			if e != nil {
				return nil, e
			}
			out = append(out, yamlPair{k, v})
		}
		return out, nil
	case yaml.SequenceNode:
		out := make([]any, len(n.Content))
		for i, c := range n.Content {
			v, e := yamlNode(c, active, false)
			if e != nil {
				return nil, e
			}
			out[i] = v
		}
		return out, nil
	case yaml.ScalarNode:
		explicit := n.Style&yaml.TaggedStyle != 0 && !untagged
		if explicit {
			switch n.Tag {
			case "!!str":
				return n.Value, nil
			case "!!int":
				v, ok, e := yamlInteger(n.Value)
				if e != nil {
					return nil, e
				}
				if !ok {
					return nil, errors.New("invalid integer")
				}
				return v, nil
			case "!!bool":
				if b, ok := yamlBool(n.Value); ok {
					return b, nil
				}
				return nil, errors.New("invalid boolean")
			case "!!null":
				if yamlNull(n.Value) {
					return nil, nil
				}
				return nil, errors.New("invalid null")
			case "!!float":
				if f, ok := yamlFloat(n.Value); ok {
					return jsonFloat(f), nil
				}
				return nil, errors.New("invalid float")
			}
		}
		if n.Style&(yaml.SingleQuotedStyle|yaml.DoubleQuotedStyle|yaml.LiteralStyle|yaml.FoldedStyle) != 0 {
			return n.Value, nil
		}
		if n.Value == "" || yamlNull(n.Value) {
			return nil, nil
		}
		if b, ok := yamlBool(n.Value); ok {
			return b, nil
		}
		if v, ok, e := yamlInteger(n.Value); ok || e != nil {
			return v, e
		}
		if !yamlLeadingZeros(n.Value) {
			if f, ok := yamlFloat(n.Value); ok {
				return jsonFloat(f), nil
			}
		}
		return n.Value, nil
	}
	return nil, errors.New("unsupported YAML node")
}
func yamlNull(s string) bool { return s == "null" || s == "Null" || s == "NULL" || s == "~" }
func yamlBool(s string) (bool, bool) {
	switch s {
	case "true", "True", "TRUE":
		return true, true
	case "false", "False", "FALSE":
		return false, true
	}
	return false, false
}
func yamlLeadingZeros(s string) bool {
	if strings.HasPrefix(s, "-") || strings.HasPrefix(s, "+") {
		s = s[1:]
	}
	if len(s) < 2 || s[0] != '0' {
		return false
	}
	for _, c := range []byte(s[1:]) {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}
func yamlInteger(s string) (any, bool, error) {
	if yamlLeadingZeros(s) {
		return nil, false, nil
	}
	negative := strings.HasPrefix(s, "-")
	raw := s
	if strings.HasPrefix(raw, "+") || negative {
		raw = raw[1:]
	}
	base := 10
	if len(raw) >= 2 {
		switch raw[:2] {
		case "0x":
			base = 16
			raw = raw[2:]
		case "0o":
			base = 8
			raw = raw[2:]
		case "0b":
			base = 2
			raw = raw[2:]
		}
	}
	if raw == "" {
		return nil, false, nil
	}
	for _, c := range []byte(raw) {
		digit := hex(c)
		if digit < 0 || digit >= base {
			return nil, false, nil
		}
	}
	v, ok := new(big.Int).SetString(raw, base)
	if !ok {
		return nil, false, nil
	}
	if negative {
		v.Neg(v)
	}
	if negative {
		min128 := new(big.Int).Neg(new(big.Int).Lsh(big.NewInt(1), 127))
		if v.Cmp(min128) < 0 {
			return nil, false, nil
		}
		if !v.IsInt64() {
			return nil, false, errors.New("YAML integer outside i64")
		}
	} else {
		if v.BitLen() > 128 {
			return nil, false, nil
		}
		if !v.IsUint64() {
			return nil, false, errors.New("YAML integer outside u64")
		}
	}
	return json.Number(v.String()), true, nil
}
func yamlFloat(s string) (float64, bool) {
	u := strings.TrimPrefix(s, "+")
	if strings.HasPrefix(u, "+") || strings.HasPrefix(u, "-") && strings.HasPrefix(s, "+") {
		return 0, false
	}
	switch u {
	case ".inf", ".Inf", ".INF":
		return math.Inf(1), true
	}
	switch s {
	case "-.inf", "-.Inf", "-.INF":
		return math.Inf(-1), true
	case ".nan", ".NaN", ".NAN":
		return math.NaN(), true
	}
	f, ok := rustfloat.Parse(u)
	return f, ok && !math.IsNaN(f) && !math.IsInf(f, 0)
}
func jsonFloat(f float64) any {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return yamlNonfinite{}
	}
	s := strconv.FormatFloat(f, 'e', -1, 64)
	i := strings.IndexByte(s, 'e')
	exp, _ := strconv.Atoi(s[i+1:])
	if exp >= -5 && exp <= 15 {
		s = strconv.FormatFloat(f, 'f', -1, 64)
		if !strings.ContainsRune(s, '.') {
			s += ".0"
		}
	} else {
		e := strconv.Itoa(exp)
		if exp >= 0 {
			e = "+" + e
		}
		s = s[:i] + "e" + e
	}
	return json.Number(s)
}

// yamlJSON deliberately can fail after a successful YAML parse. The source
// reports parse_error=false but frontmatter=null when Value cannot become JSON.
func yamlJSON(v any) (any, bool) {
	switch x := v.(type) {
	case yamlMap:
		out := map[string]any{}
		for _, p := range x {
			var key string
			switch k := p.key.(type) {
			case string:
				key = k
			case json.Number:
				key = string(k)
			case bool:
				key = strconv.FormatBool(k)
			default:
				return nil, false
			}
			val, ok := yamlJSON(p.value)
			if !ok {
				return nil, false
			}
			out[key] = val
		}
		return out, true
	case yamlTagged:
		v, ok := yamlJSON(x.value)
		return map[string]any{x.tag: v}, ok
	case []any:
		out := make([]any, len(x))
		for i, c := range x {
			v, ok := yamlJSON(c)
			if !ok {
				return nil, false
			}
			out[i] = v
		}
		return out, true
	case yamlNonfinite:
		return nil, true
	default:
		return v, true
	}
}
