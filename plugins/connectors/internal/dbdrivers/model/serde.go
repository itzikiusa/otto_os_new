package model

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/itzikiusa/otto-plugin-connectors/internal/serdejson"
	"strconv"
)

func optionalUint(raw json.RawMessage) error {
	if string(raw) == "null" {
		return nil
	}
	if _, e := strconv.ParseUint(string(raw), 10, 64); e != nil {
		return fmt.Errorf("invalid type: expected u64")
	}
	return nil
}

var querySchema = serdejson.Schema{Name: "QueryRequest", Fields: []serdejson.Field{{Name: "statement", Kind: serdejson.String, Required: true}, {Name: "max_rows", Kind: serdejson.Value, Nullable: true, Default: true, Validate: optionalUint}, {Name: "params", Kind: serdejson.Value, Nullable: true, Default: true}, {Name: "node", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "explain", Kind: serdejson.Bool, Default: true}, {Name: "confirm_write", Kind: serdejson.Bool, Default: true}, {Name: "query_id", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "timeout_ms", Kind: serdejson.Value, Nullable: true, Default: true, Validate: optionalUint}, {Name: "mask", Kind: serdejson.Bool, Nullable: true, Default: true}, {Name: "offset", Kind: serdejson.Value, Nullable: true, Default: true, Validate: optionalUint}, {Name: "cursor", Kind: serdejson.Value, Nullable: true, Default: true}, {Name: "read_only", Kind: serdejson.Bool, Default: true}}}

func (q *QueryRequest) UnmarshalJSON(raw []byte) error {
	m, e := serdejson.Parse(raw, querySchema)
	if e != nil {
		return e
	}
	canonical, e2 := json.Marshal(m)
	if e2 != nil {
		return e2
	}
	type plain QueryRequest
	var v plain
	d := json.NewDecoder(bytes.NewReader(canonical))
	d.UseNumber()
	if e := d.Decode(&v); e != nil {
		return e
	}
	*q = QueryRequest(v)
	return nil
}
func (r QueryResult) MarshalJSON() ([]byte, error) {
	type plain QueryResult
	v := plain(r)
	if v.Columns == nil {
		v.Columns = []Column{}
	}
	if v.Rows == nil {
		v.Rows = [][]any{}
	} else {
		v.Rows = append([][]any{}, v.Rows...)
		for i, row := range v.Rows {
			if row == nil {
				v.Rows[i] = []any{}
			}
		}
	}
	return json.Marshal(v)
}
func (r CompletionResponse) MarshalJSON() ([]byte, error) {
	type plain CompletionResponse
	v := plain(r)
	if v.Items == nil {
		v.Items = []CompletionItem{}
	}
	return json.Marshal(v)
}
func (r ObjectSearchResult) MarshalJSON() ([]byte, error) {
	type plain ObjectSearchResult
	v := plain(r)
	if v.Hits == nil {
		v.Hits = []ObjectHit{}
	}
	return json.Marshal(v)
}
func (r ObjectDetail) MarshalJSON() ([]byte, error) {
	type plain ObjectDetail
	v := plain(r)
	if v.Columns == nil {
		v.Columns = []ColumnDef{}
	}
	if v.PrimaryKey == nil {
		v.PrimaryKey = []string{}
	}
	if v.Indexes == nil {
		v.Indexes = []IndexDef{}
	}
	if v.ForeignKeys == nil {
		v.ForeignKeys = []ForeignKey{}
	}
	return json.Marshal(v)
}
func (r SchemaGraph) MarshalJSON() ([]byte, error) {
	type plain SchemaGraph
	v := plain(r)
	if v.Tables == nil {
		v.Tables = []GraphTable{}
	}
	if v.Edges == nil {
		v.Edges = []GraphEdge{}
	}
	return json.Marshal(v)
}
func (r GraphTable) MarshalJSON() ([]byte, error) {
	type plain GraphTable
	v := plain(r)
	if v.Columns == nil {
		v.Columns = []GraphColumn{}
	}
	return json.Marshal(v)
}
func (r IndexDef) MarshalJSON() ([]byte, error) {
	type plain IndexDef
	v := plain(r)
	if v.Columns == nil {
		v.Columns = []string{}
	}
	return json.Marshal(v)
}
func (r ForeignKey) MarshalJSON() ([]byte, error) {
	type plain ForeignKey
	v := plain(r)
	if v.Columns == nil {
		v.Columns = []string{}
	}
	if v.RefColumns == nil {
		v.RefColumns = []string{}
	}
	return json.Marshal(v)
}
func (r GraphEdge) MarshalJSON() ([]byte, error) {
	type plain GraphEdge
	v := plain(r)
	if v.FromColumns == nil {
		v.FromColumns = []string{}
	}
	if v.ToColumns == nil {
		v.ToColumns = []string{}
	}
	return json.Marshal(v)
}
func (r Capabilities) MarshalJSON() ([]byte, error) {
	type plain Capabilities
	v := plain(r)
	if v.SchemaLevels == nil {
		v.SchemaLevels = []string{}
	}
	return json.Marshal(v)
}
