// Package grpcclient implements the dynamic gRPC engine independently of host
// workspace/auth/environment resolution. Policy is a trusted host argument.
package grpcclient

import (
	"encoding/json"
	"otto/internal/serdejson"
)

type KV struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}
type DescribeRequest struct {
	Proto string `json:"proto"`
}
type InvokeRequest struct {
	URL       string  `json:"url"`
	Proto     string  `json:"proto"`
	Method    string  `json:"method"`
	Body      string  `json:"body"`
	Headers   []KV    `json:"headers"`
	TimeoutMS *uint64 `json:"timeout_ms,omitempty"`
}
type ReflectRequest struct {
	URL     string `json:"url"`
	Headers []KV   `json:"headers"`
}
type Policy struct{ AllowLocal bool }
type MethodInfo struct {
	Name            string `json:"name"`
	Full            string `json:"full"`
	InputType       string `json:"input_type"`
	OutputType      string `json:"output_type"`
	InputSchema     string `json:"input_schema"`
	ClientStreaming bool   `json:"client_streaming"`
	ServerStreaming bool   `json:"server_streaming"`
}
type ServiceInfo struct {
	Name    string       `json:"name"`
	Methods []MethodInfo `json:"methods"`
}
type DescribeResponse struct {
	Services []ServiceInfo `json:"services"`
}
type TraceStep struct {
	Label  string `json:"label"`
	Detail string `json:"detail"`
	MS     *int64 `json:"ms"`
	Level  string `json:"level"`
}
type Response struct {
	Status      uint16      `json:"status"`
	StatusText  string      `json:"status_text"`
	Headers     any         `json:"headers"`
	Body        string      `json:"body"`
	BodyBase64  string      `json:"body_base64"`
	BodyID      *string     `json:"body_id,omitempty"`
	Truncated   bool        `json:"truncated"`
	TooLarge    bool        `json:"too_large"`
	DurationMS  int64       `json:"duration_ms"`
	SizeBytes   int64       `json:"size_bytes"`
	ContentType *string     `json:"content_type"`
	Trace       []TraceStep `json:"trace"`
}

var kvSchema = serdejson.Schema{Name: "KV", Fields: []serdejson.Field{{Name: "key", Kind: serdejson.String, Default: true}, {Name: "value", Kind: serdejson.String, Default: true}}}
var headerField = serdejson.Field{Name: "headers", Kind: serdejson.Array, Default: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &kvSchema}}

func decode(data []byte, s serdejson.Schema, out any) error {
	fields, e := serdejson.Parse(data, s)
	if e != nil {
		return e
	}
	b, e2 := json.Marshal(fields)
	if e2 != nil {
		return e2
	}
	return json.Unmarshal(b, out)
}
func (v *KV) UnmarshalJSON(b []byte) error {
	type wire KV
	var w wire
	if e := decode(b, kvSchema, &w); e != nil {
		return e
	}
	*v = KV(w)
	return nil
}
func (v *DescribeRequest) UnmarshalJSON(b []byte) error {
	type wire DescribeRequest
	var w wire
	if e := decode(b, serdejson.Schema{Name: "GrpcDescribeReq", Fields: []serdejson.Field{{Name: "proto", Kind: serdejson.String, Default: true}}}, &w); e != nil {
		return e
	}
	*v = DescribeRequest(w)
	return nil
}
func (v *InvokeRequest) UnmarshalJSON(b []byte) error {
	type wire InvokeRequest
	w := wire{Headers: []KV{}}
	s := serdejson.Schema{Name: "GrpcInvokeReq", Fields: []serdejson.Field{{Name: "url", Kind: serdejson.String, Required: true}, {Name: "proto", Kind: serdejson.String, Default: true}, {Name: "method", Kind: serdejson.String, Required: true}, {Name: "body", Kind: serdejson.String, Default: true}, headerField}}
	if e := decode(b, s, &w); e != nil {
		return e
	}
	*v = InvokeRequest(w)
	return nil
}
func (v *ReflectRequest) UnmarshalJSON(b []byte) error {
	type wire ReflectRequest
	w := wire{Headers: []KV{}}
	if e := decode(b, serdejson.Schema{Name: "GrpcReflectReq", Fields: []serdejson.Field{{Name: "url", Kind: serdejson.String, Required: true}, headerField}}, &w); e != nil {
		return e
	}
	*v = ReflectRequest(w)
	return nil
}
