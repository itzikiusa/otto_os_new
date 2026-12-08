package designhall

import (
	"encoding/json"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"sort"
)

func sceneBad(s string) error { return invalidContent("scene3d: " + s) }
func ParseScene3D(b []byte) (Scene3D, error) {
	v, e := orderedjson.Decode(b)
	if e != nil {
		return Scene3D{}, sceneBad(e.Error())
	}
	return ValidateScene3D(v)
}
func ValidateScene3D(v any) (Scene3D, error) {
	schema := sceneSchema()
	o, e := normalizeSceneStruct(v, schema)
	if e != nil {
		return Scene3D{}, e
	}
	b, e := orderedjson.Marshal(o)
	if e != nil {
		return Scene3D{}, sceneBad(e.Error())
	}
	var scene Scene3D
	if e = json.Unmarshal(b, &scene); e != nil {
		return scene, sceneBad(e.Error())
	}
	return scene, validateScene(scene)
}
func normalizeSceneStruct(v any, schema serdejson.Schema) (*orderedjson.Object, error) {
	fields, e := serdejson.ParseContentValue(v, schema)
	if e != nil {
		return nil, sceneBad(e.Error())
	}
	out := orderedjson.New()
	for _, f := range schema.Fields {
		raw, ok := fields[f.Name]
		if !ok {
			if f.Kind == serdejson.Array && !f.Nullable {
				if f.FixedLength != nil {
					vec := []any{0, 0, 0}
					if schema.Name == "Object3d" && f.Name == "scale" {
						vec = []any{1, 1, 1}
					}
					out.Set(f.Name, vec)
				} else {
					out.Set(f.Name, []any{})
				}
			} else if f.Kind == serdejson.Map && !f.Nullable {
				out.Set(f.Name, orderedjson.New())
			}
			continue
		}
		value, e := orderedjson.Decode(raw)
		if e != nil {
			return nil, sceneBad(e.Error())
		}
		normalized, e := normalizeSceneField(value, f)
		if e != nil {
			return nil, e
		}
		out.Set(f.Name, normalized)
	}
	return out, nil
}
func normalizeSceneField(v any, f serdejson.Field) (any, error) {
	if v == nil && f.Nullable {
		return nil, nil
	}
	switch f.Kind {
	case serdejson.Struct:
		return normalizeSceneStruct(v, *f.Schema)
	case serdejson.Enum:
		b, e := orderedjson.Marshal(v)
		if e != nil {
			return nil, e
		}
		s, err := serdejson.ParseEnum(b, f.Variants)
		if err != nil {
			return nil, sceneBad(err.Error())
		}
		return s, nil
	case serdejson.Array:
		a, ok := v.([]any)
		if !ok {
			return v, nil
		}
		out := make([]any, len(a))
		for i, x := range a {
			var e error
			out[i], e = normalizeSceneField(x, *f.Element)
			if e != nil {
				return nil, e
			}
		}
		return out, nil
	case serdejson.Map:
		o := obj(v)
		if o == nil {
			return v, nil
		}
		keys := []string{}
		o.Range(func(k string, _ any) bool { keys = append(keys, k); return true })
		sort.Strings(keys)
		out := orderedjson.New()
		for _, k := range keys {
			x, e := normalizeSceneField(get(o, k), *f.Element)
			if e != nil {
				return nil, e
			}
			out.Set(k, x)
		}
		return out, nil
	}
	return v, nil
}
func ValidateHostContent(format string, b []byte) error {
	if format == "scene3d" {
		_, e := ParseScene3D(b)
		return e
	}
	return nil
}
func EmptySceneJSON(title string) string {
	// Source empty_scene_json retains these exact defaults and notes; callers
	// receive a real editable blockout, not a stand-in success object.
	v, _ := orderedjson.Decode([]byte(`{"type":"otto-scene3d","version":1,"background":"#0f172a","grid":true,"camera":{"position":[6,5,8],"target":[0,1,0],"fov":50},"lights":[{"id":"sun","type":"directional","position":[5,10,5],"intensity":1.2,"color":"#ffffff","shadow":true},{"id":"amb","type":"ambient","intensity":0.4}],"objects":[{"id":"floor","name":"Floor","type":"plane","position":[0,0,0],"rotation":[-90,0,0],"scale":[20,20,1],"material":{"color":"#334155","roughness":0.9},"notes":""}],"groups":[]}`))
	objects := get(v, "objects").([]any)
	obj(objects[0]).Set("notes", "Blockout for "+takeChars(title, 200))
	b, _ := orderedjson.Marshal(v)
	return string(b)
}
