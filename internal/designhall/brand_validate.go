package designhall

import (
	"encoding/json"
	"fmt"
	"otto/internal/orderedjson"
	"otto/internal/rustdebug"
	"strconv"
	"strings"
	"unicode/utf8"
)

func has(v any, k string) bool { _, ok := obj(v).Get(k); return ok }
func chars(s string) int       { return utf8.RuneCountInString(s) }
func unsigned(v any) (uint64, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	u, e := strconv.ParseUint(string(n), 10, 64)
	return u, e == nil
}
func number(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case json.Number:
		f, e := strconv.ParseFloat(string(n), 64)
		return f, e == nil
	}
	return 0, false
}
func brandPX(v any) bool     { n, ok := number(v); return ok && n >= 0 && n <= 10000 }
func brandWeight(v any) bool { n, ok := unsigned(v); return ok && n >= 1 && n <= 1000 }
func ValidTokenName(s string) bool {
	if s == "" || len(s) > 64 || !uriAlnum(s[0]) {
		return false
	}
	for i := range s {
		if !uriIDChar(s[i]) {
			return false
		}
	}
	return true
}
func ValidBrandAsset(s string) bool {
	if strings.HasPrefix(s, DesignURIPrefix) {
		return ParseDesignURI(s) != nil
	}
	return strings.HasPrefix(s, "blob:") && IsSHA(s[len("blob:"):])
}
func NormalizeHex(s string) *string {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "#") {
		return nil
	}
	h := s[1:]
	if len(h) != 3 && len(h) != 6 && len(h) != 8 {
		return nil
	}
	for _, b := range []byte(h) {
		if !(b >= 'a' && b <= 'f' || b >= 'A' && b <= 'F' || b >= '0' && b <= '9') {
			return nil
		}
	}
	if len(h) == 3 {
		h = string([]byte{h[0], h[0], h[1], h[1], h[2], h[2]})
	}
	out := "#" + strings.ToUpper(h)
	return &out
}
func ValidateBrand(v any) error {
	all := BrandIssues(v)
	if len(all) == 0 {
		return nil
	}
	msg := strings.Join(all[:min(12, len(all))], "; ")
	if len(all) > 12 {
		msg += fmt.Sprintf("; … and %d more", len(all)-12)
	}
	return invalidContent("invalid otto-brand document: " + msg)
}
func BrandIssues(v any) []string {
	out := []string{}
	root := obj(v)
	if root == nil {
		return []string{"the document must be a JSON object"}
	}
	add := func(s string) { out = append(out, s) }
	if schema, ok := root.Get("$schema"); ok && schema != "otto-brand/1" {
		b, _ := orderedjson.Marshal(schema)
		add("$schema: expected \"otto-brand/1\", got " + string(b))
	}
	if n, ok := root.Get("name"); ok {
		if s, ok := n.(string); !ok {
			add("name: must be a string")
		} else if chars(s) > 200 {
			add("name: longer than 200 characters")
		}
	}
	tokens := func(group any, name string, check func(string, *orderedjson.Object)) {
		m := obj(group)
		if m == nil {
			add(name + ": must be an object of tokens")
			return
		}
		real := 0
		m.Range(func(k string, _ any) bool {
			if !strings.HasPrefix(k, "$") {
				real++
			}
			return true
		})
		if real > 64 {
			add(name + ": at most 64 tokens")
		}
		n := 0
		m.Range(func(k string, tok any) bool {
			if strings.HasPrefix(k, "$") {
				return true
			}
			n++
			if n > 64 {
				return false
			}
			p := name + "." + k
			if !ValidTokenName(k) {
				add(p + ": token names are 1-64 letters, digits, - or _ (starting with a letter or digit)")
			}
			o := obj(tok)
			if o == nil {
				add(p + ": must be an object")
				return true
			}
			if d, ok := o.Get("$description"); ok {
				if s, ok := d.(string); !ok {
					add(p + ".$description: must be a string")
				} else if chars(s) > 2000 {
					add(p + ".$description: longer than 2000 characters")
				}
			}
			check(p, o)
			return true
		})
	}
	if c, ok := root.Get("color"); ok {
		tokens(c, "color", func(p string, t *orderedjson.Object) {
			s, ok := get(t, "$value").(string)
			if !ok {
				add(p + ".$value: a hex colour string is required")
			} else if NormalizeHex(s) == nil {
				add(p + ".$value: " + rustdebug.Quote(s) + " is not a #RGB, #RRGGBB or #RRGGBBAA colour")
			}
		})
	}
	if f, ok := root.Get("font"); ok {
		tokens(f, "font", func(p string, t *orderedjson.Object) {
			role := p
			for strings.HasPrefix(role, "font.") {
				role = strings.TrimPrefix(role, "font.")
			}
			if !inStrings(role, []string{"display", "body", "mono"}) {
				add(p + ": font roles are display | body | mono")
			}
			s, ok := get(t, "$value").(string)
			switch {
			case !ok:
				add(p + ".$value: a font family stack is required")
			case strings.TrimSpace(s) == "":
				add(p + ".$value: the family stack is empty")
			case chars(s) > 300:
				add(p + ".$value: longer than 300 characters")
			case strings.ContainsAny(s, ";{}<>\\\n\r"):
				add(p + ".$value: may not contain ; { } < > \\ or line breaks")
			}
			if w, ok := t.Get("weights"); ok {
				a, ok := w.([]any)
				if !ok {
					add(p + ".weights: must be an array")
				} else if len(a) > 9 {
					add(p + ".weights: at most 9 weights")
				} else {
					for _, x := range a {
						if !brandWeight(x) {
							add(p + ".weights: integers from 1 to 1000")
							break
						}
					}
				}
			}
		})
	}
	if t, ok := root.Get("type"); ok {
		if s, ok := t.(string); ok && s == "otto-brand" {
		} else if obj(t) != nil {
			tokens(t, "type", func(p string, t *orderedjson.Object) {
				for _, k := range []string{"size", "line"} {
					n, ok := number(get(t, k))
					if !ok || n <= 0 || !brandPX(get(t, k)) {
						add(p + "." + k + ": a positive px number is required")
					}
				}
				if !brandWeight(get(t, "weight")) {
					add(p + ".weight: an integer from 1 to 1000 is required")
				}
			})
		} else {
			add("type: must be an object of text styles")
		}
	}
	for _, g := range []string{"radius", "space"} {
		if x, ok := root.Get(g); ok {
			tokens(x, g, func(p string, t *orderedjson.Object) {
				if !brandPX(get(t, "$value")) {
					add(p + ".$value: a px number from 0 to 10000 is required")
				}
			})
		}
	}
	if l, ok := root.Get("logos"); ok {
		items, ok := l.([]any)
		if !ok {
			add("logos: must be an array")
		} else {
			if len(items) > 16 {
				add("logos: at most 16 logos")
			}
			for i, item := range items[:min(len(items), 16)] {
				p := fmt.Sprintf("logos[%d]", i)
				o := obj(item)
				if o == nil {
					add(p + ": must be an object")
					continue
				}
				n, ok := get(o, "name").(string)
				if !ok || strings.TrimSpace(n) == "" || chars(n) > 200 {
					add(p + ".name: a non-empty name is required")
				}
				if !inStrings(textValue(get(o, "kind")), []string{"full", "mark", "mono"}) {
					add(p + ".kind: one of full | mark | mono")
				}
				if a, ok := o.Get("asset"); ok && a != nil {
					if s, ok := a.(string); !ok || s != "" && !ValidBrandAsset(s) {
						add(p + ".asset: an otto://design/<id> reference or blob:<sha256>")
					}
				}
			}
		}
	}
	for _, g := range []string{"voice", "imagery"} {
		if v, ok := root.Get(g); ok {
			o := obj(v)
			if o == nil {
				add(g + ": must be an object")
				continue
			}
			if v, ok := o.Get("summary"); ok {
				if s, ok := v.(string); !ok || chars(s) > 2000 {
					add(g + ".summary: a string up to 2000 characters")
				}
			}
			for _, k := range []string{"do", "dont"} {
				if v, ok := o.Get(k); ok {
					a, ok := v.([]any)
					valid := ok && len(a) <= 20
					for _, x := range a {
						if s, ok := x.(string); !ok || chars(s) > 2000 {
							valid = false
						}
					}
					if !valid {
						add(g + "." + k + ": up to 20 strings of at most 2000 characters")
					}
				}
			}
		}
	}
	return out
}
func DefaultBrandContent(name string) []byte {
	// Literal key order matches source json! with serde_json preserve_order.
	b := []byte(`{"$schema":"otto-brand/1","name":"","color":{"primary":{"$value":"#4F46E5"},"accent":{"$value":"#F59E0B"},"ink":{"$value":"#111827"},"surface":{"$value":"#FFFFFF"}},"font":{"display":{"$value":"-apple-system, system-ui, sans-serif","weights":[700,800]},"body":{"$value":"-apple-system, system-ui, sans-serif","weights":[400,600]},"mono":{"$value":"ui-monospace, Menlo, monospace"}},"type":{"display":{"size":64,"line":72,"weight":800},"h2":{"size":40,"line":48,"weight":700},"body":{"size":17,"line":28,"weight":400}},"radius":{"sm":{"$value":8},"card":{"$value":14},"pill":{"$value":999}},"space":{"xs":{"$value":4},"sm":{"$value":8},"md":{"$value":16},"lg":{"$value":32}},"logos":[],"voice":{"summary":"","do":[],"dont":[]}}`)
	v, _ := orderedjson.Decode(b)
	obj(v).Set("name", name)
	out, _ := orderedjson.Marshal(v)
	return out
}
