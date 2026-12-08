package dbhttp

import (
	"encoding/json"
	"fmt"
	"net/http"
	"otto/internal/auth"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/dbviewer"
	"otto/internal/httpjson"
	"otto/internal/identity"
	"otto/internal/serdejson"
	"strconv"
	"strings"
)

var multiRunTargetSchema = httpjson.Schema{Name: "MultiRunTarget", Fields: []httpjson.Field{
	textField("connection_id", true), textField("node", false), {Name: "cluster_mode", Kind: httpjson.Enum, Variants: []string{"auto", "off", "custom"}, Default: true}, textField("cluster_name", false),
}}
var multiRunParamSchema = httpjson.Schema{Name: "MultiRunParam", Fields: []httpjson.Field{
	textField("name", true), {Name: "values", Kind: httpjson.Array, Required: true, Element: &httpjson.Field{Kind: httpjson.String}}, {Name: "type", Kind: httpjson.Enum, Variants: []string{"string", "number", "raw"}, Default: true}, {Name: "escape", Kind: httpjson.Bool, Default: true},
}}
var multiRunSpecSchema = httpjson.Schema{Name: "MultiRunSpec", Fields: []httpjson.Field{
	textField("statement", true), {Name: "targets", Kind: httpjson.Array, Required: true, Element: &httpjson.Field{Kind: httpjson.Struct, Schema: &multiRunTargetSchema}},
	{Name: "params", Kind: httpjson.Array, Default: true, Element: &httpjson.Field{Kind: httpjson.Struct, Schema: &multiRunParamSchema}}, uintField("max_rows"), uintField("timeout_ms"), {Name: "mask", Kind: httpjson.Bool, Nullable: true, Default: true}, {Name: "read_only", Kind: httpjson.Bool, Default: true},
}}
var startMultiRunSchema = httpjson.Schema{Name: "StartMultiRunReq", Flatten: &multiRunSpecSchema, Fields: []httpjson.Field{
	unsignedField("concurrency", 64, "usize", true), {Name: "stop_on_error", Kind: httpjson.Bool, Default: true}, {Name: "confirm_write", Kind: httpjson.Bool, Default: true}, textField("plan_hash", false),
}}

// Normalize only fields already accepted by the shared Serde schema. Nested
// struct sequences and external unit-enum maps need canonical JSON before Go
// unmarshalling; this does not reclassify extraction failures or loosen types.
func normalizeMultiRunField(raw json.RawMessage, field httpjson.Field) (json.RawMessage, error) {
	if string(raw) == "null" {
		return raw, nil
	}
	switch field.Kind {
	case httpjson.Struct:
		values, e := serdejson.Parse(raw, *field.Schema)
		if e != nil {
			return nil, e
		}
		return normalizeMultiRunFields(*field.Schema, values)
	case httpjson.Array:
		var values []json.RawMessage
		if e := json.Unmarshal(raw, &values); e != nil {
			return nil, e
		}
		if field.Element != nil {
			for i, value := range values {
				normal, e := normalizeMultiRunField(value, *field.Element)
				if e != nil {
					return nil, e
				}
				values[i] = normal
			}
		}
		return json.Marshal(values)
	case httpjson.Enum:
		name, e := serdejson.ParseEnum(raw, field.Variants)
		if e != nil {
			return nil, e
		}
		return json.Marshal(name)
	}
	return raw, nil
}
func normalizeMultiRunFields(schema httpjson.Schema, values map[string]json.RawMessage) (json.RawMessage, error) {
	out := map[string]json.RawMessage{}
	fields := append([]httpjson.Field{}, schema.Fields...)
	if schema.Flatten != nil {
		fields = append(fields, schema.Flatten.Fields...)
	}
	for _, field := range fields {
		if raw, exists := values[field.Name]; exists {
			normal, e := normalizeMultiRunField(raw, field)
			if e != nil {
				return nil, e
			}
			out[field.Name] = normal
		}
	}
	if schema.Name == "MultiRunSpec" || schema.Name == "StartMultiRunReq" {
		if _, ok := out["params"]; !ok {
			out["params"] = json.RawMessage(`[]`)
		}
	}
	switch schema.Name {
	case "MultiRunTarget":
		if _, ok := out["cluster_mode"]; !ok {
			out["cluster_mode"] = json.RawMessage(`"auto"`)
		}
	case "MultiRunParam":
		if _, ok := out["type"]; !ok {
			out["type"] = json.RawMessage(`"string"`)
		}
		if _, ok := out["escape"]; !ok {
			out["escape"] = json.RawMessage(`true`)
		}
	case "StartMultiRunReq":
		if _, ok := out["stop_on_error"]; !ok {
			out["stop_on_error"] = json.RawMessage(`true`)
		}
	}
	return json.Marshal(out)
}
func decodeMultiRun(w http.ResponseWriter, r *http.Request, schema httpjson.Schema, destination any) bool {
	fields, accepted := httpjson.Decode(w, r, schema)
	if !accepted {
		return false
	}
	normal, e := normalizeMultiRunFields(schema, fields)
	if e == nil {
		e = json.Unmarshal(normal, destination)
	}
	if e != nil {
		httpjson.Text(w, 422, "Failed to deserialize the JSON body into the target type: "+e.Error())
		return false
	}
	return true
}
func (h *handler) checkMultiRunTargets(r *http.Request, user identity.User, spec dbviewer.MultiRunSpec) ([]connectionsrepo.Connection, error) {
	conns := []connectionsrepo.Connection{}
	seen := map[string]bool{}
	for _, target := range spec.Targets {
		if seen[target.ConnectionID] {
			continue
		}
		seen[target.ConnectionID] = true
		c, e := h.o.DB.GetConnection(r.Context(), target.ConnectionID)
		if e != nil {
			return nil, e
		}
		if e = h.policy.connectionRole(r.Context(), user, c, auth.Editor); e != nil {
			return nil, e
		}
		conns = append(conns, c)
	}
	return conns, nil
}
func (h *handler) multiRun(w http.ResponseWriter, r *http.Request, route routeSpec, ids map[string]string, user identity.User) {
	db := h.o.DB
	ctx := r.Context()
	id := ids["rid"]
	switch route.template {
	case "/db/multi-run/plan":
		var spec dbviewer.MultiRunSpec
		if !decodeMultiRun(w, r, multiRunSpecSchema, &spec) {
			return
		}
		if _, e := h.checkMultiRunTargets(r, user, spec); e != nil {
			problem(w, r, e)
			return
		}
		value, e := db.MultiRunPlan(ctx, user.ID, spec)
		reply(w, r, value, e)
	case "/db/multi-runs":
		if r.Method == "GET" || r.Method == "HEAD" {
			writeJSON(w, r, 200, db.MultiRunList(user.ID, user.IsRoot))
			return
		}
		var req dbviewer.StartMultiRunRequest
		if !decodeMultiRun(w, r, startMultiRunSchema, &req) {
			return
		}
		conns, e := h.checkMultiRunTargets(r, user, req.MultiRunSpec)
		if e != nil {
			problem(w, r, e)
			return
		}
		job, plan, e := db.MultiRunStart(ctx, user.ID, req)
		if e != nil {
			problem(w, r, e)
			return
		}
		if req.ConfirmWrite && h.o.OnConfirmedWrite != nil {
			for _, run := range plan.Runs {
				if run.NeedsConfirm {
					for _, conn := range conns {
						if conn.ID == plan.Targets[run.Target].ConnectionID {
							c, statement := conn, run.Statement
							go h.o.OnConfirmedWrite(user, c, statement)
							break
						}
					}
				}
			}
		}
		writeJSON(w, r, 202, job)
	case "/db/multi-runs/{rid}":
		since, accepted := multiRunSince(w, r)
		if !accepted {
			return
		}
		value, e := db.MultiRunGetSince(user.ID, user.IsRoot, id, since)
		reply(w, r, value, e)
	case "/db/multi-runs/{rid}/items/{index}":
		raw := ids["index"]
		index, e := strconv.ParseUint(strings.TrimPrefix(raw, "+"), 10, 64)
		if e != nil {
			httpjson.Text(w, 400, fmt.Sprintf("Invalid URL: Cannot parse `%s` to a `usize`", raw))
			return
		}
		bounded := int(min(index, uint64(^uint(0)>>1)))
		detail, e := db.MultiRunItem(user.ID, user.IsRoot, id, bounded)
		if e != nil {
			problem(w, r, e)
			return
		}
		conn, e := db.GetConnection(ctx, detail.ConnectionID)
		if e == nil {
			e = h.policy.connectionRole(ctx, user, conn, auth.Editor)
		}
		reply(w, r, detail, e)
	case "/db/multi-runs/{rid}/cancel":
		value, e := db.MultiRunCancel(user.ID, user.IsRoot, id)
		reply(w, r, value, e)
	default:
		problem(w, r, core.Error{Kind: core.NotFound, Detail: "multi-run"})
	}
}
func multiRunSince(w http.ResponseWriter, r *http.Request) (*uint64, bool) {
	var found bool
	var result uint64
	for _, part := range strings.Split(r.URL.RawQuery, "&") {
		key, value, _ := strings.Cut(part, "=")
		key = formQueryComponent(key)
		if key != "since" {
			continue
		}
		if found {
			httpjson.Text(w, 400, "Failed to deserialize query string: duplicate field `since`")
			return nil, false
		}
		found = true
		value = formQueryComponent(value)
		n, e := strconv.ParseUint(strings.TrimPrefix(value, "+"), 10, 64)
		if e != nil {
			reason := "invalid digit found in string"
			if value == "" {
				reason = "cannot parse integer from empty string"
			} else if num, ok := e.(*strconv.NumError); ok && num.Err == strconv.ErrRange {
				reason = "number too large to fit in target type"
			}
			httpjson.Text(w, 400, "Failed to deserialize query string: since: "+reason)
			return nil, false
		}
		result = n
	}
	if !found {
		return nil, true
	}
	return &result, true
}

// form_urlencoded leaves malformed percent escapes verbatim and replaces
// malformed UTF-8; unknown query keys must not make extraction fail.
func formQueryComponent(s string) string {
	hex := func(c byte) int {
		switch {
		case c >= '0' && c <= '9':
			return int(c - '0')
		case c >= 'a' && c <= 'f':
			return int(c-'a') + 10
		case c >= 'A' && c <= 'F':
			return int(c-'A') + 10
		}
		return -1
	}
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '+' {
			out = append(out, ' ')
		} else if s[i] == '%' && i+2 < len(s) && hex(s[i+1]) >= 0 && hex(s[i+2]) >= 0 {
			out = append(out, byte(hex(s[i+1])*16+hex(s[i+2])))
			i += 2
		} else {
			out = append(out, s[i])
		}
	}
	return strings.ToValidUTF8(string(out), "�")
}
