// Package excalidraw ports the source pure split/merge adapter shared by assist
// engines. It has no scene repository, agent, filesystem or rendering dependency.
package excalidraw

import (
	"bytes"
	"encoding/json"
	"otto/internal/orderedjson"
)

type Keep struct {
	Elements []any
	Extras   *orderedjson.Object
}

func emptyKeep() Keep      { return Keep{Elements: []any{}, Extras: orderedjson.New()} }
func (k Keep) Empty() bool { return len(k.Elements) == 0 && k.Extras.Len() == 0 }
func get(v any, key string) (any, bool) {
	o, ok := v.(*orderedjson.Object)
	if !ok {
		return nil, false
	}
	return o.Get(key)
}
func str(v any) (string, bool)       { s, ok := v.(string); return s, ok }
func ElementID(v any) (string, bool) { id, _ := get(v, "id"); return str(id) }
func elementType(v any) string       { x, _ := get(v, "type"); s, _ := str(x); return s }
func arrowEnd(v any, simple, full string) (string, bool) {
	s, _ := get(v, simple)
	x, ok := get(s, "id")
	if !ok {
		f, _ := get(v, full)
		x, _ = get(f, "elementId")
	}
	return str(x)
}
func pick(v any, keys ...string) *orderedjson.Object {
	o := orderedjson.New()
	for _, key := range keys {
		if x, ok := get(v, key); ok && x != nil {
			o.Set(key, orderedjson.Clone(x))
		}
	}
	return o
}
func shape(t string) bool     { return t == "rectangle" || t == "ellipse" || t == "diamond" }
func agentType(t string) bool { return shape(t) || t == "arrow" || t == "text" }
func object(entries ...orderedjson.Entry) *orderedjson.Object {
	o := orderedjson.New()
	for _, e := range entries {
		o.Set(e.Key, e.Value)
	}
	return o
}

func Split(source string) (string, Keep) {
	parsed, err := orderedjson.Decode([]byte(source))
	if err != nil {
		return source, emptyKeep()
	}
	root, ok := parsed.(*orderedjson.Object)
	if !ok {
		return source, emptyKeep()
	}
	value, _ := root.Remove("elements")
	all, ok := value.([]any)
	if !ok {
		return source, emptyKeep()
	}
	live := []any{}
	for _, e := range all {
		deleted, _ := get(e, "isDeleted")
		if deleted != true {
			live = append(live, e)
		}
	}
	keptIDs := map[string]bool{}
	kept := map[int]bool{}
	keepElement := func(i int, e any) {
		kept[i] = true
		if id, ok := ElementID(e); ok {
			keptIDs[id] = true
		}
	}
	for i, e := range live {
		typ := elementType(e)
		_, a := arrowEnd(e, "start", "startBinding")
		_, b := arrowEnd(e, "end", "endBinding")
		if !agentType(typ) || (typ == "arrow" && !a && !b) {
			keepElement(i, e)
		}
	}
	for {
		grew := false
		for i, e := range live {
			if kept[i] {
				continue
			}
			bound := false
			switch elementType(e) {
			case "arrow":
				a, aok := arrowEnd(e, "start", "startBinding")
				b, bok := arrowEnd(e, "end", "endBinding")
				bound = aok && keptIDs[a] || bok && keptIDs[b]
			case "text":
				v, _ := get(e, "containerId")
				id, ok := str(v)
				bound = ok && keptIDs[id]
			}
			if bound {
				keepElement(i, e)
				grew = true
			}
		}
		if !grew {
			break
		}
	}
	labels := map[string]any{}
	for i, e := range live {
		if kept[i] || elementType(e) != "text" {
			continue
		}
		v, _ := get(e, "containerId")
		if id, ok := str(v); ok {
			labels[id] = e
		}
	}
	labelOf := func(e any) any {
		if l, _ := get(e, "label"); l != nil {
			if _, ok := l.(*orderedjson.Object); ok {
				return orderedjson.Clone(l)
			}
		}
		id, ok := ElementID(e)
		if !ok {
			return nil
		}
		text, ok := labels[id]
		if !ok {
			return nil
		}
		value, present := get(text, "originalText")
		if !present {
			value, _ = get(text, "text")
		}
		s, ok := str(value)
		if !ok {
			return nil
		}
		l := object(orderedjson.Entry{Key: "text", Value: s})
		for _, key := range []string{"fontSize", "fontFamily"} {
			if v, ok := get(text, key); ok {
				l.Set(key, orderedjson.Clone(v))
			}
		}
		return l
	}
	view := []any{}
	for i, e := range live {
		if kept[i] {
			continue
		}
		typ := elementType(e)
		var out *orderedjson.Object
		switch {
		case shape(typ):
			out = pick(e, "type", "id", "x", "y", "width", "height", "backgroundColor", "strokeColor", "fillStyle", "roundness")
		case typ == "arrow":
			out = pick(e, "type", "id", "strokeColor")
			if a, ok := arrowEnd(e, "start", "startBinding"); ok {
				out.Set("start", object(orderedjson.Entry{Key: "id", Value: a}))
			}
			if b, ok := arrowEnd(e, "end", "endBinding"); ok {
				out.Set("end", object(orderedjson.Entry{Key: "id", Value: b}))
			}
		default:
			cid, _ := get(e, "containerId")
			if s, ok := str(cid); ok && s != "" {
				continue
			}
			out = pick(e, "type", "id", "x", "y", "fontSize", "fontFamily", "strokeColor")
			text, ok := get(e, "originalText")
			if !ok {
				text, ok = get(e, "text")
			}
			if !ok {
				text = ""
			}
			out.Set("text", orderedjson.Clone(text))
		}
		if typ != "text" {
			if label := labelOf(e); label != nil {
				out.Set("label", label)
			}
		}
		view = append(view, out)
	}
	elements := []any{}
	for i, e := range live {
		if kept[i] {
			elements = append(elements, e)
		}
	}
	doc := object(orderedjson.Entry{Key: "type", Value: "excalidraw"}, orderedjson.Entry{Key: "version", Value: json.Number("2")}, orderedjson.Entry{Key: "source", Value: "otto"}, orderedjson.Entry{Key: "elements", Value: view})
	raw, err := orderedjson.Marshal(doc)
	if err != nil {
		return source, emptyKeep()
	}
	var pretty bytes.Buffer
	if err = json.Indent(&pretty, raw, "", "  "); err == nil {
		raw = pretty.Bytes()
	}
	return string(raw), Keep{Elements: elements, Extras: root}
}
func Merge(agentSource string, keep Keep) string {
	if keep.Empty() {
		return agentSource
	}
	parsed, err := orderedjson.Decode([]byte(agentSource))
	if err != nil {
		return agentSource
	}
	root, ok := parsed.(*orderedjson.Object)
	if !ok {
		return agentSource
	}
	keptIDs := map[string]bool{}
	for _, e := range keep.Elements {
		if id, ok := ElementID(e); ok {
			keptIDs[id] = true
		}
	}
	raw, _ := root.Remove("elements")
	all, _ := raw.([]any)
	elements := []any{}
	for _, e := range all {
		if id, ok := ElementID(e); !ok || !keptIDs[id] {
			elements = append(elements, e)
		}
	}
	for _, e := range keep.Elements {
		elements = append(elements, orderedjson.Clone(e))
	}
	root.Set("elements", elements)
	keep.Extras.Range(func(key string, value any) bool {
		mine, present := root.Get(key)
		if key == "files" {
			if m, ok := mine.(*orderedjson.Object); ok {
				if theirs, ok := value.(*orderedjson.Object); ok {
					theirs.Range(func(k string, v any) bool {
						if _, exists := m.Get(k); !exists {
							m.Set(k, orderedjson.Clone(v))
						}
						return true
					})
					return true
				}
			}
		}
		if !present {
			root.Set(key, orderedjson.Clone(value))
		}
		return true
	})
	rawJSON, err := orderedjson.Marshal(root)
	if err != nil {
		return agentSource
	}
	return string(rawJSON)
}
