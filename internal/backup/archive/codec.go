package archive

import (
	"encoding/json"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"strconv"
)

func StateArchiveSchema() serdejson.Schema {
	root := serdejson.Schema{Name: "ArchiveRoot", Fields: []serdejson.Field{{Name: "id", Kind: serdejson.String, Required: true}, {Name: "kind", Kind: serdejson.String, Required: true}, {Name: "owner_id", Kind: serdejson.String, Nullable: true}}}
	file := serdejson.Schema{Name: "ArchiveFile", Fields: []serdejson.Field{{Name: "root", Kind: serdejson.String, Required: true}, {Name: "path", Kind: serdejson.String, Required: true}, {Name: "sha256", Kind: serdejson.String, Required: true}, {Name: "content_base64", Kind: serdejson.String, Required: true}}}
	return serdejson.Schema{Name: "StateArchive", Fields: []serdejson.Field{{Name: "archive_format", Kind: serdejson.Uint32, Required: true}, {Name: "schema_version", Kind: serdejson.Int64, Required: true}, {Name: "daemon_version", Kind: serdejson.String, Required: true}, {Name: "snapshot_at", Kind: serdejson.String, Required: true}, {Name: "records", Kind: serdejson.Map, Required: true, Element: &serdejson.Field{Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Map, Element: &serdejson.Field{Kind: serdejson.Value}}}}, {Name: "roots", Kind: serdejson.Array, Required: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &root}}, {Name: "files", Kind: serdejson.Array, Required: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &file}}, {Name: "excluded", Kind: serdejson.Array, Required: true, Element: &serdejson.Field{Kind: serdejson.String}}, {Name: "reconnect", Kind: serdejson.Array, Required: true, Element: &serdejson.Field{Kind: serdejson.String}}}}
}
func ParseArchiveJSON(raw []byte) (StateArchive, error) {
	schema := StateArchiveSchema()
	fields, e := serdejson.Parse(raw, schema)
	if e != nil {
		return StateArchive{}, e
	}
	o := orderedjson.New()
	for _, f := range schema.Fields {
		if b, ok := fields[f.Name]; ok {
			v, e := orderedjson.Decode(b)
			if e != nil {
				return StateArchive{}, e
			}
			o.Set(f.Name, v)
		}
	}
	return archiveFromValue(o), nil
}
func ParseArchiveValue(v any) (StateArchive, error) {
	if _, e := serdejson.ParseContentValue(v, StateArchiveSchema()); e != nil {
		return StateArchive{}, e
	}
	return archiveFromValue(v), nil
}
func selected(v any, names ...string) map[string]any {
	out := map[string]any{}
	switch x := v.(type) {
	case *orderedjson.Object:
		for _, k := range names {
			out[k], _ = x.Get(k)
		}
	case map[string]any:
		for _, k := range names {
			out[k] = x[k]
		}
	case []any:
		for i, k := range names {
			if i < len(x) {
				out[k] = x[i]
			}
		}
	}
	return out
}
func entries(v any, visit func(string, any)) {
	switch x := v.(type) {
	case *orderedjson.Object:
		x.Range(func(k string, v any) bool { visit(k, v); return true })
	case map[string]any:
		for k, v := range x {
			visit(k, v)
		}
	}
}
func signed(v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case uint64:
		return int64(x)
	case int:
		return int64(x)
	case json.Number:
		n, _ := strconv.ParseInt(string(x), 10, 64)
		return n
	}
	return 0
}
func unsigned(v any) uint64 {
	switch x := v.(type) {
	case uint64:
		return x
	case int64:
		return uint64(x)
	case int:
		return uint64(x)
	case uint32:
		return uint64(x)
	case json.Number:
		n, _ := strconv.ParseUint(string(x), 10, 64)
		return n
	}
	return 0
}
func stringsOf(v any) []string {
	out := []string{}
	if a, ok := v.([]any); ok {
		for _, v := range a {
			out = append(out, v.(string))
		}
	}
	return out
}
func archiveFromValue(v any) StateArchive {
	m := selected(v, "archive_format", "schema_version", "daemon_version", "snapshot_at", "records", "roots", "files", "excluded", "reconnect")
	out := StateArchive{ArchiveFormat: uint32(unsigned(m["archive_format"])), SchemaVersion: signed(m["schema_version"]), DaemonVersion: text(m["daemon_version"]), SnapshotAt: text(m["snapshot_at"]), Records: map[string][]Row{}, Roots: []Root{}, Files: []File{}, Excluded: stringsOf(m["excluded"]), Reconnect: stringsOf(m["reconnect"])}
	entries(m["records"], func(table string, v any) {
		rows := []Row{}
		for _, v := range v.([]any) {
			r := Row{}
			entries(v, func(k string, v any) { r[k] = orderedjson.Clone(v) })
			rows = append(rows, r)
		}
		out.Records[table] = rows
	})
	for _, v := range m["roots"].([]any) {
		m := selected(v, "id", "kind", "owner_id")
		var owner *string
		if v, ok := m["owner_id"].(string); ok {
			owner = &v
		}
		out.Roots = append(out.Roots, Root{ID: text(m["id"]), Kind: text(m["kind"]), OwnerID: owner})
	}
	for _, v := range m["files"].([]any) {
		m := selected(v, "root", "path", "sha256", "content_base64")
		out.Files = append(out.Files, File{Root: text(m["root"]), Path: text(m["path"]), SHA256: text(m["sha256"]), ContentBase64: text(m["content_base64"])})
	}
	return out
}
func (a *StateArchive) UnmarshalJSON(raw []byte) error {
	value, e := ParseArchiveJSON(raw)
	if e == nil {
		*a = value
	}
	return e
}
