package brokers

import (
	"encoding/json"
	"fmt"
	"otto/internal/serdejson"
)

type StartPosition struct {
	Type        string
	Offset      int64
	TimestampMS int64
}
type OffsetResetMode struct {
	Mode   string
	Offset int64
}
type ReplaySelector struct {
	Type                  string
	Count                 uint64
	Partition             int32
	From, To, TimestampMS int64
	Limit                 uint64
}

// Internal tags buffer strict Content before dispatching the selected variant.
func taggedFields(b []byte, tag string, variants []string, fields map[string][]serdejson.Field) (map[string]json.RawMessage, string, error) {
	head, e := serdejson.Parse(b, serdejson.Schema{Name: "internally tagged enum", StrictUnknown: true, Flatten: &serdejson.Schema{Name: "tagged content", StrictUnknown: true}, Fields: []serdejson.Field{{Name: tag, Kind: serdejson.VariantIdentifier, Variants: variants, Required: true}}})
	if e != nil {
		return nil, "", e
	}
	var name string
	if err := json.Unmarshal(head[tag], &name); err != nil {
		return nil, "", err
	}
	f := []serdejson.Field{{Name: tag, Kind: serdejson.VariantIdentifier, Variants: variants, Required: true}}
	f = append(f, fields[name]...)
	values, err := serdejson.ParseContent(b, serdejson.Schema{Name: "variant " + name, Fields: f})
	if err != nil {
		return nil, "", err
	}
	return values, name, nil
}
func extract(f map[string]json.RawMessage, k string, d any) error {
	if raw, ok := f[k]; ok {
		return json.Unmarshal(raw, d)
	}
	return nil
}
func (v *StartPosition) UnmarshalJSON(b []byte) error {
	f, n, e := taggedFields(b, "type", []string{"beginning", "latest", "offset", "timestamp"}, map[string][]serdejson.Field{"offset": {{Name: "offset", Kind: serdejson.Int64, Required: true}}, "timestamp": {{Name: "timestamp_ms", Kind: serdejson.Int64, Required: true}}})
	if e != nil {
		return e
	}
	x := StartPosition{Type: n}
	if e = extract(f, "offset", &x.Offset); e != nil {
		return e
	}
	if e = extract(f, "timestamp_ms", &x.TimestampMS); e != nil {
		return e
	}
	*v = x
	return nil
}
func (v StartPosition) MarshalJSON() ([]byte, error) {
	switch v.Type {
	case "", "latest":
		return []byte(`{"type":"latest"}`), nil
	case "beginning":
		return []byte(`{"type":"beginning"}`), nil
	case "offset":
		return json.Marshal(struct {
			Type   string `json:"type"`
			Offset int64  `json:"offset"`
		}{"offset", v.Offset})
	case "timestamp":
		return json.Marshal(struct {
			Type        string `json:"type"`
			TimestampMS int64  `json:"timestamp_ms"`
		}{"timestamp", v.TimestampMS})
	}
	return nil, fmt.Errorf("invalid StartPosition %q", v.Type)
}
func (v *OffsetResetMode) UnmarshalJSON(b []byte) error {
	f, n, e := taggedFields(b, "mode", []string{"earliest", "latest", "offset", "timestamp"}, map[string][]serdejson.Field{"offset": {{Name: "offset", Kind: serdejson.Int64, Required: true}}})
	if e != nil {
		return e
	}
	x := OffsetResetMode{Mode: n}
	if e = extract(f, "offset", &x.Offset); e != nil {
		return e
	}
	*v = x
	return nil
}
func (v OffsetResetMode) MarshalJSON() ([]byte, error) {
	if v.Mode == "offset" {
		return json.Marshal(struct {
			Mode   string `json:"mode"`
			Offset int64  `json:"offset"`
		}{v.Mode, v.Offset})
	}
	return json.Marshal(struct {
		Mode string `json:"mode"`
	}{v.Mode})
}
func (v *ReplaySelector) UnmarshalJSON(b []byte) error {
	f, n, e := taggedFields(b, "type", []string{"latest", "offset_range", "timestamp"}, map[string][]serdejson.Field{"latest": {{Name: "count", Kind: serdejson.Usize, Required: true}}, "offset_range": {{Name: "partition", Kind: serdejson.Int32, Required: true}, {Name: "from", Kind: serdejson.Int64, Required: true}, {Name: "to", Kind: serdejson.Int64, Required: true}}, "timestamp": {{Name: "timestamp_ms", Kind: serdejson.Int64, Required: true}, {Name: "limit", Kind: serdejson.Usize, Required: true}}})
	if e != nil {
		return e
	}
	x := ReplaySelector{Type: n}
	for _, field := range []struct {
		name string
		dst  any
	}{{"count", &x.Count}, {"partition", &x.Partition}, {"from", &x.From}, {"to", &x.To}, {"timestamp_ms", &x.TimestampMS}, {"limit", &x.Limit}} {
		if e = extract(f, field.name, field.dst); e != nil {
			return e
		}
	}
	*v = x
	return nil
}
func validateStartPosition(b json.RawMessage) error {
	var v StartPosition
	return json.Unmarshal(b, &v)
}
func validateOffsetResetMode(b json.RawMessage) error {
	var v OffsetResetMode
	return json.Unmarshal(b, &v)
}
func validateReplaySelector(b json.RawMessage) error {
	var v ReplaySelector
	return json.Unmarshal(b, &v)
}
func validateHeaderPair(b json.RawMessage) error {
	schema := serdejson.Schema{Name: "tuple", Fields: []serdejson.Field{{Name: "0", Kind: serdejson.String, Required: true}, {Name: "1", Kind: serdejson.String, Required: true}}}
	if len(b) == 0 || b[0] != '[' {
		return fmt.Errorf("invalid type, expected a tuple of size 2")
	}
	_, e := serdejson.Parse(b, schema)
	if e != nil {
		return e
	}
	return nil
}

var schemaTunnelConfig = serdejson.Schema{Name: "SshTunnelConfig", Fields: []serdejson.Field{{Name: "host", Kind: serdejson.String, Required: true}, {Name: "port", Kind: serdejson.Uint16, Default: true}, {Name: "user", Kind: serdejson.String, Default: true}, {Name: "identity_file", Kind: serdejson.String, Nullable: true, Default: true}}}

func (v *TunnelConfig) UnmarshalJSON(b []byte) error {
	f, e := serdejson.Parse(b, schemaTunnelConfig)
	if e != nil {
		return e
	}
	type plain TunnelConfig
	x := plain{Port: 22}
	raw, err := json.Marshal(f)
	if err != nil {
		return err
	}
	if err = json.Unmarshal(raw, &x); err != nil {
		return err
	}
	*v = TunnelConfig(x)
	return nil
}
func (v *GroupResetReq) UnmarshalJSON(b []byte) error {
	schema := serdejson.Schema{Name: "GroupResetReq", StrictUnknown: true, Fields: []serdejson.Field{{Name: "timestamp_ms", Kind: serdejson.Int64, Default: true, Nullable: true}, {Name: "topic", Kind: serdejson.String, Default: true, Nullable: true}, {Name: "confirm", Kind: serdejson.Bool, Default: true}}, Flatten: &serdejson.Schema{Name: "offset reset mode", StrictUnknown: true, Fields: []serdejson.Field{{Name: "mode", Kind: serdejson.VariantIdentifier, Variants: []string{"earliest", "latest", "offset", "timestamp"}, Required: true}}}}
	f, e := serdejson.Parse(b, schema)
	if e != nil {
		return e
	}
	var x GroupResetReq
	if err := json.Unmarshal(b, &x.Mode); err != nil {
		return err
	}
	for _, field := range []struct {
		name string
		dst  any
	}{{"timestamp_ms", &x.TimestampMS}, {"topic", &x.Topic}, {"confirm", &x.Confirm}} {
		if err := extract(f, field.name, field.dst); err != nil {
			return err
		}
	}
	*v = x
	return nil
}
func (v *ConsumeHTTPReq) UnmarshalJSON(b []byte) error {
	reqSchema := schemaConsumeReq
	optsSchema := schemaConsumeOpts
	reqSchema.Flatten = &optsSchema
	outer := serdejson.Schema{Name: "ConsumeHttpReq", Flatten: &reqSchema}
	f, e := serdejson.Parse(b, outer)
	if e != nil {
		return e
	}
	raw, err := json.Marshal(f)
	if err != nil {
		return err
	}
	var x ConsumeHTTPReq
	if err = json.Unmarshal(raw, &x.Req); err != nil {
		return err
	}
	if err = json.Unmarshal(raw, &x.Opts); err != nil {
		return err
	}
	*v = x
	return nil
}
