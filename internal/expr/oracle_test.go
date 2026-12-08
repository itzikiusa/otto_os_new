package expr

import (
	"encoding/json"
	"os"
	"testing"
)

func TestActualSourceOracle(t *testing.T) {
	raw, e := os.ReadFile("testdata/source-oracle.json")
	if e != nil {
		t.Fatal(e)
	}
	var data struct {
		Rows []struct {
			Request struct {
				ID, Op, Source string
				Context        json.RawMessage
			}
			Result struct {
				Value json.RawMessage
				Error *string
			}
		}
	}
	if e = json.Unmarshal(raw, &data); e != nil {
		t.Fatal(e)
	}
	if len(data.Rows) != 133 {
		t.Fatalf("actual source row count %d", len(data.Rows))
	}
	for _, row := range data.Rows {
		t.Run(row.Request.ID, func(t *testing.T) {
			var got json.RawMessage
			var e error
			switch row.Request.Op {
			case "validate":
				e = Validate(row.Request.Source)
				if e == nil {
					got = json.RawMessage("true")
				}
			case "render":
				got, _ = json.Marshal(RenderTemplate(row.Request.Source, row.Request.Context))
			case "bool":
				got, _ = json.Marshal(EvalBool(row.Request.Source, row.Request.Context))
			default:
				got, e = Eval(row.Request.Source, row.Request.Context)
			}
			if row.Result.Error != nil {
				if e == nil || e.Error() != *row.Result.Error {
					t.Fatalf("source %q want error %q; got %s %v", row.Request.Source, *row.Result.Error, got, e)
				}
				return
			}
			if e != nil || string(got) != string(row.Result.Value) {
				t.Fatalf("source %q want %s; got %s %v", row.Request.Source, row.Result.Value, got, e)
			}
		})
	}
}
