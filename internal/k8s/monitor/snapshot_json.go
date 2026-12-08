package monitor

import (
	"encoding/json"
	"otto/internal/serdejson"
)

var containerSnapSchema = serdejson.Schema{Name: "ContainerSnap", Fields: []serdejson.Field{
	{Name: "restarts", Kind: serdejson.Int64, Required: true},
	{Name: "last_reason", Kind: serdejson.String, Required: true},
	{Name: "last_exit", Kind: serdejson.Int64, Required: true, Validate: func(raw json.RawMessage) error { var n int32; return json.Unmarshal(raw, &n) }},
	{Name: "last_finished", Kind: serdejson.String, Nullable: true},
	{Name: "waiting_reason", Kind: serdejson.String, Required: true},
}}
var podSnapSchema = serdejson.Schema{Name: "PodSnap", Fields: []serdejson.Field{
	{Name: "namespace", Kind: serdejson.String, Required: true},
	{Name: "name", Kind: serdejson.String, Required: true},
	{Name: "phase", Kind: serdejson.String, Required: true},
	{Name: "ready", Kind: serdejson.Bool, Required: true},
	{Name: "owner_kind", Kind: serdejson.String, Required: true},
	{Name: "owner", Kind: serdejson.String, Required: true},
	{Name: "workload_kind", Kind: serdejson.String, Required: true},
	{Name: "workload", Kind: serdejson.String, Required: true},
	{Name: "node", Kind: serdejson.String, Required: true},
	{Name: "containers", Kind: serdejson.Map, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &containerSnapSchema}, Required: true},
	{Name: "mem_limit", Kind: serdejson.Int64, Required: true},
	{Name: "cpu_request", Kind: serdejson.Int64, Required: true},
	{Name: "images", Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.String}, Required: true},
	{Name: "labels", Kind: serdejson.Map, Element: &serdejson.Field{Kind: serdejson.String}, Required: true},
	{Name: "created", Kind: serdejson.String, Required: true},
	{Name: "deleting", Kind: serdejson.Bool, Required: true},
	{Name: "first_port", Kind: serdejson.Uint32, Nullable: true, Default: true, Validate: func(raw json.RawMessage) error { var port uint16; return json.Unmarshal(raw, &port) }},
	{Name: "pod_reason", Kind: serdejson.String, Default: true},
	{Name: "version", Kind: serdejson.String, Default: true},
}}

func (s *ContainerSnap) UnmarshalJSON(raw []byte) error {
	type wire ContainerSnap
	var value wire
	if e := decodeStruct(raw, containerSnapSchema, &value); e != nil {
		return e
	}
	*s = ContainerSnap(value)
	return nil
}
func (p *PodSnap) UnmarshalJSON(raw []byte) error {
	type wire PodSnap
	value := wire(DefaultPodSnap())
	if e := decodeStruct(raw, podSnapSchema, &value); e != nil {
		return e
	}
	*p = PodSnap(value)
	return nil
}
func (p PodSnap) MarshalJSON() ([]byte, error) {
	type wire PodSnap
	if p.Containers == nil {
		p.Containers = map[string]ContainerSnap{}
	}
	if p.Images == nil {
		p.Images = []string{}
	}
	if p.Labels == nil {
		p.Labels = map[string]string{}
	}
	return json.Marshal(wire(p))
}
func (s *Snapshot) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.ParseMap(raw, serdejson.Field{Kind: serdejson.Struct, Schema: &podSnapSchema})
	if e != nil {
		return e
	}
	// ParseMap has already visited every duplicate value in source order. Only
	// then may decoding materialize the last value for each map key.
	wire, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	type snapshotMap map[string]PodSnap
	var value snapshotMap
	if err = json.Unmarshal(wire, &value); err != nil {
		return err
	}
	*s = Snapshot(value)
	return nil
}
func (s Snapshot) MarshalJSON() ([]byte, error) {
	type snapshotMap map[string]PodSnap
	if s == nil {
		return []byte("{}"), nil
	}
	return json.Marshal(snapshotMap(s))
}
func (c *Class) UnmarshalJSON(raw []byte) error {
	v, e := serdejson.ParseEnum(raw, []string{"oom", "crash", "probe", "planned", "completed", "unknown"})
	if e == nil {
		*c = Class(v)
	}
	return e
}
