package connectionimport

import (
	"encoding/json"
	"otto/internal/connectionsrepo"
	"otto/internal/orderedjson"
	"strconv"
	"strings"
)

func ParseNoSQLBooster(content string) ([]ParsedConnection, []string) {
	out, warnings := []ParsedConnection{}, []string{}
	root, e := orderedjson.Decode([]byte(content))
	if e != nil {
		return out, append(warnings, "could not parse app.json: "+e.Error())
	}
	conns, ok := at(root, "connections").([]any)
	if !ok {
		return out, warnings
	}
	for _, c := range conns {
		name := asString(at(c, "name"))
		if strings.TrimSpace(name) == "" {
			name = "Unnamed"
		}
		kind := connectionsrepo.Mongodb
		uri, ok := at(c, "uri").(*orderedjson.Object)
		if !ok {
			if raw, ok := at(c, "uri").(string); ok {
				params := orderedjson.New()
				params.Set("conn_string", raw)
				out = append(out, ParsedConnection{Source: Nosqlbooster, Name: name, Kind: &kind, Params: params, Supported: true, NeedsPassword: strings.Contains(raw, "@")})
			} else {
				warnings = append(warnings, "'"+name+"' has no URI — skipped")
			}
			continue
		}
		scheme := asString(at(uri, "scheme"))
		if scheme == "" {
			scheme = "mongodb"
		}
		srv := asciiLower(scheme) == "mongodb+srv"
		username, database := stringPointer(at(uri, "username")), stringPointer(at(uri, "database"))
		hosts := []string{}
		if arr, ok := at(uri, "hosts").([]any); ok {
			for _, h := range arr {
				host, ok := at(h, "host").(string)
				if !ok || host == "" {
					continue
				}
				if port := JSONPort(at(h, "port")); port != nil && !srv {
					host += ":" + strconv.FormatUint(uint64(*port), 10)
				}
				hosts = append(hosts, host)
			}
		}
		if len(hosts) == 0 {
			warnings = append(warnings, "'"+name+"' has no hosts — skipped")
			continue
		}
		options := [][2]string{}
		if o, ok := at(uri, "options").(*orderedjson.Object); ok {
			o.Range(func(k string, v any) bool {
				switch x := v.(type) {
				case string:
					options = append(options, [2]string{k, x})
				case bool, json.Number, float64:
					if raw, e := orderedjson.Marshal(x); e == nil {
						options = append(options, [2]string{k, string(raw)})
					}
				}
				return true
			})
		}
		params := orderedjson.New()
		params.Set("conn_string", mongoURI(scheme, username, hosts, database, options))
		out = append(out, ParsedConnection{Source: Nosqlbooster, Name: name, Kind: &kind, Params: params, Supported: true, NeedsPassword: username != nil && *username != ""})
	}
	return out, warnings
}
