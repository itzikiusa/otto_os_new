package workflowhttp

import (
	"encoding/json"
	"otto/internal/serdejson"
)

func decodeCursor(raw []byte, out *cursor) error {
	m, e := serdejson.Parse(raw, serdejson.Schema{Name: "Cursor", Fields: []serdejson.Field{{Name: "run", Kind: serdejson.String, Required: true}, {Name: "generation", Kind: serdejson.Int64, Required: true}, {Name: "after", Kind: serdejson.Int64, Required: true}}})
	if e != nil {
		return e
	}
	b, e2 := json.Marshal(m)
	if e2 != nil {
		return e2
	}
	return json.Unmarshal(b, out)
}
