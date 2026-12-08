// Package workflows owns source workflow semantics. It does not launch work
// merely by parsing a graph or constructing a value.
package workflows

import (
	"encoding/json"
	"math"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
)

type RetryPolicy struct {
	MaxAttempts uint32  `json:"max_attempts"`
	BackoffMS   uint64  `json:"backoff_ms"`
	Factor      float64 `json:"factor"`
}

func (p RetryPolicy) Clamped() RetryPolicy {
	p.MaxAttempts = min(p.MaxAttempts, 5)
	p.BackoffMS = min(p.BackoffMS, 60000)
	if math.IsNaN(p.Factor) || math.IsInf(p.Factor, 0) || p.Factor < 1 {
		p.Factor = 2
	} else {
		p.Factor = min(p.Factor, 10)
	}
	return p
}
func (p RetryPolicy) MarshalJSON() ([]byte, error) {
	return orderedjson.Marshal(struct {
		MaxAttempts uint32          `json:"max_attempts"`
		BackoffMS   uint64          `json:"backoff_ms"`
		Factor      json.RawMessage `json:"factor"`
	}{p.MaxAttempts, p.BackoffMS, serdejson.MarshalFloat64(p.Factor)})
}

type Node struct {
	ID     string          `json:"id"`
	Kind   string          `json:"kind"`
	Name   string          `json:"name"`
	X      float64         `json:"x"`
	Y      float64         `json:"y"`
	Params json.RawMessage `json:"params"`
	Retry  *RetryPolicy    `json:"retry,omitempty"`
}
type Edge struct {
	ID        string  `json:"id"`
	Source    string  `json:"source"`
	Target    string  `json:"target"`
	Condition *string `json:"condition,omitempty"`
}

func (n Node) MarshalJSON() ([]byte, error) {
	return orderedjson.Marshal(struct {
		ID     string          `json:"id"`
		Kind   string          `json:"kind"`
		Name   string          `json:"name"`
		X      json.RawMessage `json:"x"`
		Y      json.RawMessage `json:"y"`
		Params json.RawMessage `json:"params"`
		Retry  *RetryPolicy    `json:"retry,omitempty"`
	}{n.ID, n.Kind, n.Name, serdejson.MarshalFloat64(n.X), serdejson.MarshalFloat64(n.Y), n.Params, n.Retry})
}

type Graph struct {
	Nodes []Node `json:"nodes"`
	Edges []Edge `json:"edges"`
}
type RunScope struct {
	ContinueUnfinished bool    `json:"continue_unfinished"`
	StartNode          *string `json:"start_node"`
	OnlyNode           bool    `json:"only_node"`
	AdoptStart         bool    `json:"adopt_start"`
}

var retrySchema = serdejson.Schema{Name: "RetryPolicy", Fields: []serdejson.Field{
	{Name: "max_attempts", Kind: serdejson.Uint32, Default: true},
	{Name: "backoff_ms", Kind: serdejson.Uint64, Default: true},
	{Name: "factor", Kind: serdejson.Float64, Default: true},
}}
var nodeSchema = serdejson.Schema{Name: "WorkflowNode", Fields: []serdejson.Field{
	{Name: "id", Kind: serdejson.String, Required: true},
	{Name: "kind", Kind: serdejson.String, Required: true},
	{Name: "name", Kind: serdejson.String, Default: true},
	{Name: "x", Kind: serdejson.Float64, Default: true},
	{Name: "y", Kind: serdejson.Float64, Default: true},
	{Name: "params", Kind: serdejson.Value, Default: true},
	{Name: "retry", Kind: serdejson.Struct, Schema: &retrySchema, Nullable: true, Default: true},
}}
var edgeSchema = serdejson.Schema{Name: "WorkflowEdge", Fields: []serdejson.Field{
	{Name: "id", Kind: serdejson.String, Required: true},
	{Name: "source", Kind: serdejson.String, Required: true},
	{Name: "target", Kind: serdejson.String, Required: true},
	{Name: "condition", Kind: serdejson.String, Nullable: true, Default: true},
}}
var graphSchema = serdejson.Schema{Name: "WorkflowGraph", Fields: []serdejson.Field{
	{Name: "nodes", Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &nodeSchema}, Default: true},
	{Name: "edges", Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &edgeSchema}, Default: true},
}}

// Decode the original bytes before encoding/json's whole-document validation.
// The shared visitor preserves source early type errors, duplicate fields,
// positional structs, strict numbers and Unicode. Encoding/json only assigns
// the already validated canonical fields into the initialized typed alias.
func assign(raw []byte, schema serdejson.Schema, out any) *serdejson.Error {
	fields, e := serdejson.Parse(raw, schema)
	if e != nil {
		return e
	}
	return assignFields(fields, schema, out)
}
func assignFields(fields map[string]json.RawMessage, schema serdejson.Schema, out any) *serdejson.Error {
	for _, field := range schema.Fields {
		value, ok := fields[field.Name]
		if !ok {
			continue
		}
		switch field.Kind {
		case serdejson.Float64:
			normalized, err := serdejson.NormalizeNumber(string(value))
			if err != nil {
				panic("validated workflow float: " + err.Error())
			}
			fields[field.Name] = json.RawMessage(normalized)
		case serdejson.Value:
			materialized, err := orderedjson.Decode(value)
			if err != nil {
				panic("validated workflow value: " + err.Error())
			}
			fields[field.Name], err = orderedjson.Marshal(materialized)
			if err != nil {
				panic("materialized workflow value: " + err.Error())
			}
		}
	}
	canonical, _ := orderedjson.Marshal(fields)
	if err := json.Unmarshal(canonical, out); err != nil {
		panic("validated workflow assignment: " + err.Error())
	}
	return nil
}
func ParseRetryPolicy(raw []byte) (RetryPolicy, *serdejson.Error) {
	type plain RetryPolicy
	out := plain{Factor: 2}
	e := assign(raw, retrySchema, &out)
	return RetryPolicy(out), e
}
func (p *RetryPolicy) UnmarshalJSON(raw []byte) error {
	v, e := ParseRetryPolicy(raw)
	if e != nil {
		return e
	}
	*p = v
	return nil
}
func ParseNode(raw []byte) (Node, *serdejson.Error) {
	type plain Node
	out := plain{Params: json.RawMessage("null")}
	e := assign(raw, nodeSchema, &out)
	return Node(out), e
}
func (n *Node) UnmarshalJSON(raw []byte) error {
	v, e := ParseNode(raw)
	if e != nil {
		return e
	}
	*n = v
	return nil
}
func ParseEdge(raw []byte) (Edge, *serdejson.Error) {
	type plain Edge
	var out plain
	e := assign(raw, edgeSchema, &out)
	return Edge(out), e
}
func (e *Edge) UnmarshalJSON(raw []byte) error {
	v, err := ParseEdge(raw)
	if err != nil {
		return err
	}
	*e = v
	return nil
}
func ParseGraph(raw []byte) (Graph, *serdejson.Error) {
	type plain Graph
	out := plain{Nodes: []Node{}, Edges: []Edge{}}
	e := assign(raw, graphSchema, &out)
	return Graph(out), e
}
func (g *Graph) UnmarshalJSON(raw []byte) error {
	v, e := ParseGraph(raw)
	if e != nil {
		return e
	}
	*g = v
	return nil
}
func (g Graph) MarshalJSON() ([]byte, error) {
	type plain Graph
	v := plain(g)
	if v.Nodes == nil {
		v.Nodes = []Node{}
	}
	if v.Edges == nil {
		v.Edges = []Edge{}
	}
	return orderedjson.Marshal(v)
}
