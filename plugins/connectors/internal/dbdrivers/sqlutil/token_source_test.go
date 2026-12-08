package sqlutil

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"github.com/itzikiusa/otto-plugin-connectors/internal/sqlast"
	"testing"
)

type tokenRecording struct {
	Dialect   sqlast.Dialect      `json:"dialect"`
	SQL       string              `json:"sql"`
	PagingSQL string              `json:"paging_sql"`
	Limited   bool                `json:"limited"`
	Route     string              `json:"route"`
	Result    json.RawMessage     `json:"result"`
	Error     *sqlast.WorkerError `json:"error"`
}
type tokenRecordings struct {
	sqlast.Parser
	Cases []tokenRecording
}

func (p tokenRecordings) Tokenize(_ context.Context, r sqlast.TokenizeRequest) (*sqlast.Tokens, error) {
	for _, c := range p.Cases {
		if c.Dialect == r.Dialect && c.SQL == r.SQL {
			if c.Error != nil {
				return nil, c.Error
			}
			var tokens sqlast.Tokens
			if e := json.Unmarshal(c.Result, &tokens); e != nil {
				return nil, e
			}
			return &tokens, nil
		}
	}
	return nil, fmt.Errorf("missing actual tokenizer fixture %q", r.SQL)
}
func TestActualPinnedTokenizerPagingAndCHRouting(t *testing.T) {
	raw, e := os.ReadFile("testdata/tokenizer-documents.json")
	if e != nil {
		t.Fatal(e)
	}
	var fixtures tokenRecordings
	if e = json.Unmarshal(raw, &fixtures); e != nil {
		t.Fatal(e)
	}
	if len(fixtures.Cases) != 20 {
		t.Fatal("fixture obligation drift", len(fixtures.Cases))
	}
	for _, c := range fixtures.Cases {
		t.Run(c.SQL, func(t *testing.T) {
			if c.Dialect == sqlast.Generic {
				r, e := InjectRowLimitWithParser(context.Background(), fixtures, c.PagingSQL, 3, nil)
				if e != nil || r.Limited != c.Limited {
					t.Fatal(r, e, "limited", c.Limited)
				}
				if !c.Limited && r.SQL != c.PagingSQL {
					t.Fatal("changed unrewriteable SQL", r)
				}
			} else {
				r, e := ReadClassWithParser(context.Background(), fixtures, Clickhouse, c.SQL)
				expected := map[string]ReadClass{"Read": Read, "Write": Write, "Unknown": Unknown}[c.Route]
				if e != nil || r != expected {
					t.Fatal(r, e, "want", expected)
				}
			}
		})
	}
}
