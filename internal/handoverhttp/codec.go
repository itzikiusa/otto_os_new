package handoverhttp

import (
	"bytes"
	"encoding/json"
	"net/http"
	"otto/internal/handover"
	"otto/internal/httpjson"
	"otto/internal/serdejson"
	"strings"
)

func optional(name string, kind serdejson.Kind) serdejson.Field {
	return serdejson.Field{Name: name, Kind: kind, Nullable: true, Default: true}
}
func parseTarget(raw []byte) (handover.Target, *serdejson.Error) {
	tag := serdejson.Field{Name: "kind", Kind: serdejson.VariantIdentifier, Variants: []string{"new_agent", "existing_session"}, Required: true}
	var kind string
	var payload []byte
	if b := bytes.TrimSpace(raw); len(b) > 0 && b[0] == '[' {
		if _, e := serdejson.ParseField(raw, serdejson.Field{Kind: serdejson.Value}); e != nil {
			return handover.Target{}, e
		}
		var items []json.RawMessage
		_ = json.Unmarshal(raw, &items)
		if len(items) == 0 {
			return handover.Target{}, &serdejson.Error{Category: serdejson.Data, Message: "missing field `kind`"}
		}
		if _, e := serdejson.ParseField(items[0], tag); e != nil {
			return handover.Target{}, e
		}
		_ = json.Unmarshal(items[0], &kind)
		payload, _ = json.Marshal(items[1:])
	} else {
		head, e := serdejson.Parse(raw, serdejson.Schema{Name: "internally tagged enum HandoverTarget", StrictUnknown: true, Fields: []serdejson.Field{tag}})
		if e != nil {
			fixed := *e
			fixed.Message = strings.ReplaceAll(fixed.Message, "struct internally tagged enum HandoverTarget", "internally tagged enum HandoverTarget")
			return handover.Target{}, &fixed
		}
		_ = json.Unmarshal(head["kind"], &kind)
		// Remove only the exact tag, preserving all remaining duplicate encounter
		// order for Serde's buffered struct-variant decoder.
		d := json.NewDecoder(bytes.NewReader(raw))
		_, _ = d.Token()
		var out bytes.Buffer
		out.WriteByte('{')
		n := 0
		for d.More() {
			key, e := d.Token()
			if e != nil {
				return handover.Target{}, &serdejson.Error{Category: serdejson.Syntax, Message: e.Error()}
			}
			var value json.RawMessage
			if e = d.Decode(&value); e != nil {
				return handover.Target{}, &serdejson.Error{Category: serdejson.Syntax, Message: e.Error()}
			}
			if key.(string) == "kind" {
				continue
			}
			if n > 0 {
				out.WriteByte(',')
			}
			n++
			k, _ := json.Marshal(key)
			out.Write(k)
			out.WriteByte(':')
			out.Write(value)
		}
		out.WriteByte('}')
		payload = out.Bytes()
	}
	name := "provider"
	variant := "NewAgent"
	if kind == "existing_session" {
		name = "session_id"
		variant = "ExistingSession"
	}
	fields, e := serdejson.ParseContent(payload, serdejson.Schema{Name: "variant HandoverTarget::" + variant, Fields: []serdejson.Field{{Name: name, Kind: serdejson.String, Required: true}}})
	if e != nil {
		return handover.Target{}, e
	}
	var text string
	_ = json.Unmarshal(fields[name], &text)
	v := handover.Target{Kind: kind}
	if kind == "new_agent" {
		v.Provider = text
	} else {
		v.SessionID = text
	}
	return v, nil
}
func targetField(target *handover.Target) serdejson.Field {
	return serdejson.Field{Name: "target", Required: true, Decode: func(raw []byte) (int, *serdejson.Error) {
		value, n, e := serdejson.DecodeFieldPrefixAtDepth(raw, serdejson.Field{Kind: serdejson.Value}, 1)
		if e != nil {
			return n, e
		}
		parsed, failure := parseTarget(value)
		if failure == nil {
			*target = parsed
		}
		e = failure
		return n, e
	}}
}
func decodeBegin(w http.ResponseWriter, r *http.Request) (handover.Request, bool) {
	var target handover.Target
	fields, ok := httpjson.Decode(w, r, httpjson.Schema{Name: "HandoverReq", Fields: []serdejson.Field{targetField(&target), optional("focus", serdejson.String), optional("title", serdejson.String), optional("brief", serdejson.String), optional("include_git", serdejson.Bool), optional("fast", serdejson.Bool), optional("archive_source", serdejson.Bool)}})
	if !ok {
		return handover.Request{}, false
	}
	return handover.Request{Target: target, Focus: httpjson.StringField(fields, "focus"), Title: httpjson.StringField(fields, "title"), Brief: httpjson.StringField(fields, "brief"), IncludeGit: httpjson.BoolField(fields, "include_git"), Fast: httpjson.BoolField(fields, "fast"), ArchiveSource: httpjson.BoolField(fields, "archive_source")}, true
}
func decodeBrief(w http.ResponseWriter, r *http.Request) (handover.BriefRequest, bool) {
	fields, ok := httpjson.Decode(w, r, httpjson.Schema{Name: "HandoverBriefReq", Fields: []serdejson.Field{optional("focus", serdejson.String), optional("include_git", serdejson.Bool), optional("fast", serdejson.Bool)}})
	return handover.BriefRequest{Focus: httpjson.StringField(fields, "focus"), IncludeGit: httpjson.BoolField(fields, "include_git"), Fast: httpjson.BoolField(fields, "fast")}, ok
}
func decodeAction(w http.ResponseWriter, r *http.Request) (string, bool) {
	fields, ok := httpjson.Decode(w, r, httpjson.Schema{Name: "DeliveryActionReq", Fields: []serdejson.Field{{Name: "delivery_id", Kind: serdejson.String, Required: true}}})
	if !ok {
		return "", false
	}
	return *httpjson.StringField(fields, "delivery_id"), true
}
