package site

import (
	"encoding/json"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
)

func pinnedSchema() serdejson.Schema {
	return serdejson.Schema{Name: "PinnedRef", Fields: []serdejson.Field{{Name: "role", Kind: serdejson.String, Required: true}, {Name: "uri", Kind: serdejson.String, Required: true}, {Name: "artifact_id", Kind: serdejson.String, Required: true}, {Name: "version_id", Kind: serdejson.String, Nullable: true}, {Name: "seq", Kind: serdejson.Int64, Nullable: true}, {Name: "title", Kind: serdejson.String, Required: true}, {Name: "policy", Kind: serdejson.String, Required: true}, {Name: "missing", Kind: serdejson.Bool, Required: true}, {Name: "poster_pinned", Kind: serdejson.Bool, Default: true}, {Name: "poster_blob", Kind: serdejson.String, Nullable: true, Default: true}}}
}

// Source serde_json::from_value failure discards the entire old pin set.
func parsePinnedSet(raw []byte) *[]PinnedRef {
	v, e := orderedjson.Decode(raw)
	if e != nil {
		return nil
	}
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := []PinnedRef{}
	for _, item := range arr {
		fields, failure := serdejson.ParseContentValue(item, pinnedSchema())
		if failure != nil {
			return nil
		}
		normal := orderedjson.New()
		for _, f := range pinnedSchema().Fields {
			if b, found := fields[f.Name]; found {
				x, e := orderedjson.Decode(b)
				if e != nil {
					return nil
				}
				normal.Set(f.Name, x)
			}
		}
		b, e := orderedjson.Marshal(normal)
		if e != nil {
			return nil
		}
		var pin PinnedRef
		if e = json.Unmarshal(b, &pin); e != nil {
			return nil
		}
		out = append(out, pin)
	}
	return &out
}
