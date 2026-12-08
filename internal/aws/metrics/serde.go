package metrics

import (
	"encoding/json"
	"errors"
	"otto/internal/chronotime"
	"otto/internal/serdejson"
)

func decodeStruct(raw []byte, schema serdejson.Schema, target any) error {
	fields, e := serdejson.Parse(raw, schema)
	if e != nil {
		return e
	}
	canonical, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	return json.Unmarshal(canonical, target)
}
func timestampField(name string) serdejson.Field {
	return serdejson.Field{Name: name, Kind: serdejson.String, Required: true, Validate: func(raw json.RawMessage) error { var v chronotime.Time; return json.Unmarshal(raw, &v) }}
}
func optionalFloat(name string) serdejson.Field {
	return serdejson.Field{Name: name, Kind: serdejson.Value, Nullable: true, Validate: func(raw json.RawMessage) error {
		if string(raw) == "null" {
			return nil
		}
		_, e := serdejson.NormalizeNumber(string(raw))
		return e
	}}
}

var pointSchema = serdejson.Schema{Name: "Point", Fields: []serdejson.Field{timestampField("t"), optionalFloat("v")}}
var seriesSchema = serdejson.Schema{Name: "Series", Fields: []serdejson.Field{
	{Name: "id", Kind: serdejson.String, Required: true}, {Name: "metric", Kind: serdejson.String, Required: true}, {Name: "stat", Kind: serdejson.String, Required: true},
	{Name: "unit", Kind: serdejson.Enum, Variants: units, Required: true}, {Name: "label", Kind: serdejson.String, Required: true},
	{Name: "points", Kind: serdejson.Array, Required: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &pointSchema}},
	optionalFloat("current"), optionalFloat("min"), optionalFloat("max"), optionalFloat("sum"), optionalFloat("avg"),
}}
var responseSchema = serdejson.Schema{Name: "MetricsResp", Fields: []serdejson.Field{
	{Name: "namespace", Kind: serdejson.String, Required: true}, {Name: "dim_name", Kind: serdejson.String, Required: true}, {Name: "dim_value", Kind: serdejson.String, Required: true},
	{Name: "range", Kind: serdejson.Enum, Variants: []string{"1h", "6h", "24h", "7d", "30d"}, Required: true},
	{Name: "period_seconds", Kind: serdejson.Value, Required: true, Validate: func(raw json.RawMessage) error {
		if string(raw) == "null" {
			return errors.New("invalid type: null, expected u32")
		}
		var v uint32
		return json.Unmarshal(raw, &v)
	}},
	timestampField("start"), timestampField("end"), {Name: "series", Kind: serdejson.Array, Required: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &seriesSchema}},
}}

func (p *Point) UnmarshalJSON(raw []byte) error {
	type plain Point
	var v plain
	if e := decodeStruct(raw, pointSchema, &v); e != nil {
		return e
	}
	*p = Point(v)
	return nil
}
func (s *Series) UnmarshalJSON(raw []byte) error {
	type plain Series
	var v plain
	if e := decodeStruct(raw, seriesSchema, &v); e != nil {
		return e
	}
	*s = Series(v)
	return nil
}
func (r *Response) UnmarshalJSON(raw []byte) error {
	type plain Response
	var v plain
	if e := decodeStruct(raw, responseSchema, &v); e != nil {
		return e
	}
	*r = Response(v)
	return nil
}
