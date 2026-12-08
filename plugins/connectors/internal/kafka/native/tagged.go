package native

import (
	"encoding/json"
	"fmt"
	"github.com/itzikiusa/otto-plugin-connectors/internal/serdejson"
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
