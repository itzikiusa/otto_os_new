package apiclientstream

import (
	"encoding/json"
	"otto/internal/apiclient"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
)

type openSpec struct {
	Action, Kind string
	Request      apiclient.ExecuteRequest
}

func decodeOpen(raw []byte) (openSpec, error) {
	f := func(name string, kind serdejson.Kind, required, nullable bool) serdejson.Field {
		return serdejson.Field{Name: name, Kind: kind, Required: required, Default: !required, Nullable: nullable}
	}
	req := serdejson.Schema{Name: "ExecuteApiReq", Fields: []serdejson.Field{f("method", serdejson.String, true, false), f("url", serdejson.String, true, false), f("headers", serdejson.Value, false, true), f("query", serdejson.Value, false, true), f("body_mode", serdejson.String, false, false), f("body", serdejson.String, false, false), f("auth", serdejson.Value, false, true), f("environment_id", serdejson.String, false, true), f("timeout_ms", serdejson.Uint64, false, true), f("follow_redirects", serdejson.Bool, false, true), f("verify_ssl", serdejson.Bool, false, true), f("vars", serdejson.Value, false, true), f("ssh_connection_id", serdejson.String, false, true), f("confirm_new_host", serdejson.Bool, false, false)}}
	nested := f("request", serdejson.Struct, true, false)
	nested.Schema = &req
	fields, err := serdejson.Parse(raw, serdejson.Schema{Name: "OpenSpec", Fields: []serdejson.Field{f("action", serdejson.String, true, false), f("kind", serdejson.String, true, false), nested}})
	if err != nil {
		return openSpec{}, &plainWireError{err.Plain()}
	}
	var s openSpec
	json.Unmarshal(fields["action"], &s.Action)
	json.Unmarshal(fields["kind"], &s.Kind)
	if e := json.Unmarshal(fields["request"], &s.Request); e != nil {
		return openSpec{}, e
	}
	return s, nil
}

type plainWireError struct{ s string }

func (e *plainWireError) Error() string { return e.s }
func action(raw []byte) (string, string) {
	v, err := orderedjson.Decode(raw)
	if err != nil {
		return "", ""
	}
	m, ok := v.(*orderedjson.Object)
	if !ok {
		return "", ""
	}
	a, _ := m.Get("action")
	d, _ := m.Get("data")
	as, _ := a.(string)
	ds, _ := d.(string)
	return as, ds
}
