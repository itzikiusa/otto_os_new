package designhall

import (
	"encoding/json"
	"fmt"
	"otto/internal/orderedjson"
	"otto/internal/rustutf8"
	"strings"
	"unicode"
)

func jsonValueEqual(a, b any) bool {
	switch x := a.(type) {
	case *orderedjson.Object:
		y := obj(b)
		if y == nil || x.Len() != y.Len() {
			return false
		}
		equal := true
		x.Range(func(k string, v any) bool {
			other, ok := y.Get(k)
			equal = ok && jsonValueEqual(v, other)
			return equal
		})
		return equal
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for i := range x {
			if !jsonValueEqual(x[i], y[i]) {
				return false
			}
		}
		return true
	case json.Number:
		y, ok := b.(json.Number)
		return ok && x == y
	case float64:
		y, ok := b.(float64)
		return ok && x == y
	case string:
		y, ok := b.(string)
		return ok && x == y
	case bool:
		y, ok := b.(bool)
		return ok && x == y
	default:
		return a == nil && b == nil
	}
}

type diffPaths struct {
	paths []string
	total int
}

func (d *diffPaths) push(p string) {
	d.total++
	if len(d.paths) < 20 {
		if p == "" {
			p = "$"
		}
		d.paths = append(d.paths, takeChars(p, 120))
	}
}
func (d *diffPaths) values(a, b any, path string, depth int) {
	if jsonValueEqual(a, b) {
		return
	}
	if depth >= 4 {
		d.push(path)
		return
	}
	switch x := a.(type) {
	case *orderedjson.Object:
		if y := obj(b); y != nil {
			x.Range(func(k string, va any) bool {
				p := joinPath(path, k)
				if vb, ok := y.Get(k); ok {
					d.values(va, vb, p, depth+1)
				} else {
					d.push("-" + p)
				}
				return true
			})
			y.Range(func(k string, _ any) bool {
				if _, ok := x.Get(k); !ok {
					d.push("+" + joinPath(path, k))
				}
				return true
			})
			return
		}
	case []any:
		if y, ok := b.([]any); ok {
			mx, my := arrayByID(x), arrayByID(y)
			if mx != nil && my != nil && (mx.Len() > 0 || my.Len() > 0) {
				mx.Range(func(id string, va any) bool {
					p := path + "[" + id + "]"
					if vb, ok := my.Get(id); ok {
						d.values(va, vb, p, depth+1)
					} else {
						d.push("-" + p)
					}
					return true
				})
				my.Range(func(id string, _ any) bool {
					if _, ok := mx.Get(id); !ok {
						d.push("+" + path + "[" + id + "]")
					}
					return true
				})
			} else {
				for i := 0; i < max(len(x), len(y)); i++ {
					p := fmt.Sprintf("%s[%d]", path, i)
					if i >= len(x) {
						d.push("+" + p)
					} else if i >= len(y) {
						d.push("-" + p)
					} else {
						d.values(x[i], y[i], p, depth+1)
					}
				}
			}
			return
		}
	}
	d.push(path)
}
func arrayByID(a []any) *orderedjson.Object {
	o := orderedjson.New()
	for _, x := range a {
		id, ok := get(x, "id").(string)
		if !ok {
			return nil
		}
		o.Set(id, x)
	}
	return o
}
func SummarizeDiff(encoding Encoding, old, next []byte) json.RawMessage {
	size := orderedjson.New()
	size.Set("old_bytes", len(old))
	size.Set("new_bytes", len(next))
	o := orderedjson.New()
	kind := "binary"
	if encoding == EncodingText {
		kind = "text"
	}
	if encoding == EncodingJSON {
		kind = "json"
	}
	o.Set("kind", kind)
	o.Set("size", size)
	switch encoding {
	case EncodingJSON:
		a, ea := orderedjson.Decode(old)
		b, eb := orderedjson.Decode(next)
		if ea != nil || eb != nil {
			o.Set("unparsed", true)
		} else {
			d := diffPaths{paths: []string{}}
			d.values(a, b, "", 0)
			o.Set("changed_paths", d.paths)
			o.Set("changed_total", d.total)
		}
	case EncodingText:
		a, b := rustLines(rustutf8.Lossy(old)), rustLines(rustutf8.Lossy(next))
		counts := map[string]int{}
		for _, l := range a {
			counts[strings.TrimRightFunc(l, unicode.IsSpace)]++
		}
		for _, l := range b {
			counts[strings.TrimRightFunc(l, unicode.IsSpace)]--
		}
		added, removed := 0, 0
		for _, c := range counts {
			if c > 0 {
				removed += c
			} else {
				added -= c
			}
		}
		o.Set("old_lines", len(a))
		o.Set("new_lines", len(b))
		o.Set("lines_added", added)
		o.Set("lines_removed", removed)
	}
	raw, _ := orderedjson.Marshal(o)
	return raw
}
