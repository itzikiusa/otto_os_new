package vault

import (
	"net/http"
	"otto/internal/httpjson"
	"otto/internal/serdejson"
	"strconv"
	"strings"
)

func vaultRequestSchema(kind, method string) *httpjson.Schema {
	s := httpjson.Schema{}
	str := func(name string, required, nullable, def bool) httpjson.Field {
		return httpjson.Field{Name: name, Kind: httpjson.String, Required: required, Nullable: nullable, Default: def}
	}
	switch {
	case kind == "collection" && method == "POST":
		s.Name = "CreateVaultReq"
		s.Fields = []httpjson.Field{str("name", true, false, false), str("root_path", false, true, true), {Name: "okf", Kind: httpjson.Bool, Default: true}}
	case kind == "vault" && method == "PATCH":
		s.Name = "PatchVaultReq"
		s.Fields = []httpjson.Field{str("name", false, true, true), {Name: "okf", Kind: httpjson.Bool, Nullable: true, Default: true}}
	case kind == "note" && method == "PUT":
		s.Name = "WriteNoteReq"
		s.Fields = []httpjson.Field{str("path", true, false, false), str("content", true, false, false), str("if_hash", false, true, true), {Name: "autosave", Kind: httpjson.Bool, Default: true}}
	case kind == "file":
		s.Name = "WriteTextFileReq"
		s.Fields = []httpjson.Field{str("path", true, false, false), str("content", true, false, false), str("if_hash", false, true, true)}
	case kind == "rename":
		s.Name = "RenameReq"
		s.Fields = []httpjson.Field{str("from", true, false, false), str("to", true, false, false)}
	case kind == "folder":
		s.Name = "FolderReq"
		s.Fields = []httpjson.Field{str("path", true, false, false)}
	case kind == "search":
		s.Name = "SearchReq"
		s.Fields = []httpjson.Field{str("query", false, false, true), str("tag", false, true, true), str("path_prefix", false, true, true), str("okf_type", false, true, true), {Name: "limit", Kind: serdejson.Usize, Default: true}}
	case kind == "trash/restore":
		s.Name = "RestoreTrashReq"
		s.Fields = []httpjson.Field{str("destination", false, true, false)}
	case kind == "history/restore":
		s.Name = "RestoreRevisionReq"
		s.Fields = []httpjson.Field{str("version", true, false, false), str("if_hash", true, false, false)}
	default:
		return nil
	}
	return &s
}
func queryFormDecode(raw string) string {
	raw = strings.ReplaceAll(raw, "+", " ")
	out := make([]byte, 0, len(raw))
	for i := 0; i < len(raw); i++ {
		if raw[i] == '%' && i+2 < len(raw) {
			a := hex(raw[i+1])
			b := hex(raw[i+2])
			if a >= 0 && b >= 0 {
				out = append(out, byte(a*16+b))
				i += 2
				continue
			}
		}
		out = append(out, raw[i])
	}
	return lossyUTF8(out)
}
func parseVaultQuery(w http.ResponseWriter, r *http.Request, kind string) (map[string]string, bool) {
	fields := map[string]string{}
	required := map[string]bool{}
	switch kind {
	case "dir", "asset":
		fields["path"] = "string"
	case "note":
		if r.Method == "PUT" {
			return map[string]string{}, true
		}
		fields["path"] = "string"
	case "backlinks":
		fields["path"] = "string"
		required["path"] = true
		fields["context_offset"] = "unsigned"
		fields["context_limit"] = "unsigned"
		fields["offset"] = "unsigned"
		fields["limit"] = "unsigned"
		fields["with_total"] = "bool"
	case "switcher":
		fields["q"] = "string"
	case "history":
		fields["path"] = "string"
		fields["before"] = "string"
	case "graph":
		for _, k := range []string{"mode", "path"} {
			fields[k] = "string"
		}
		for _, k := range []string{"depth", "edge_budget"} {
			fields[k] = "unsigned"
		}
		for _, k := range []string{"tags", "orphans", "reserved", "ghosts"} {
			fields[k] = "bool"
		}
	default:
		return map[string]string{}, true
	}
	out := map[string]string{}
	reject := func(msg string) (map[string]string, bool) {
		httpjson.Text(w, 400, "Failed to deserialize query string: "+msg)
		return nil, false
	}
	for _, entry := range strings.Split(r.URL.RawQuery, "&") {
		if entry == "" {
			continue
		}
		key, val, _ := strings.Cut(entry, "=")
		key, val = queryFormDecode(key), queryFormDecode(val)
		typ, known := fields[key]
		if !known {
			continue
		}
		if _, seen := out[key]; seen {
			return reject("duplicate field `" + key + "`")
		}
		switch typ {
		case "bool":
			if val != "true" && val != "false" {
				return reject(key + ": provided string was not `true` or `false`")
			}
		case "unsigned":
			n, err := strconv.ParseUint(strings.TrimPrefix(val, "+"), 10, 64)
			if err != nil || val == "" {
				msg := "invalid digit found in string"
				if val == "" {
					msg = "cannot parse integer from empty string"
				} else if err != nil && strings.Contains(err.Error(), "value out of range") {
					msg = "number too large to fit in target type"
				}
				return reject(key + ": " + msg)
			}
			val = strconv.FormatUint(n, 10)
		}
		out[key] = val
	}
	// All query structs have at most one required field, in source field order.
	for _, k := range []string{"path"} {
		if required[k] {
			if _, found := out[k]; !found {
				return reject("missing field `" + k + "`")
			}
		}
	}
	return out, true
}
