package sqlaccess

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"github.com/itzikiusa/otto-plugin-connectors/internal/core"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"github.com/itzikiusa/otto-plugin-connectors/internal/sqlast"
	"reflect"
	"testing"
)

type recordedCase struct {
	Dialect sqlast.Dialect      `json:"dialect"`
	SQL     string              `json:"sql"`
	Result  json.RawMessage     `json:"result"`
	Error   *sqlast.WorkerError `json:"error"`
}
type recordedParser map[string]recordedCase

func key(d sqlast.Dialect, s string) string { return string(d) + "\x00" + s }
func (p recordedParser) Parse(_ context.Context, d sqlast.Dialect, s string) (*sqlast.Document, error) {
	c, ok := p[key(d, s)]
	if !ok {
		return nil, fmt.Errorf("no recorded upstream parse for %q", s)
	}
	if c.Error != nil {
		return nil, c.Error
	}
	return sqlast.DecodeDocument(c.Result)
}
func (recordedParser) Tokenize(context.Context, sqlast.TokenizeRequest) (*sqlast.Tokens, error) {
	panic("AST policy used tokenizer")
}
func (recordedParser) Format(context.Context, sqlast.FormatRequest) (string, error) {
	panic("AST policy used formatter")
}
func loadRecorded(t *testing.T, path string) (recordedParser, []recordedCase) {
	t.Helper()
	raw, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	var data struct {
		Cases []recordedCase `json:"cases"`
	}
	if e = json.Unmarshal(raw, &data); e != nil {
		t.Fatal(e)
	}
	out := recordedParser{}
	for _, c := range data.Cases {
		out[key(c.Dialect, c.SQL)] = c
	}
	return out, data.Cases
}
func TestActualSourceASTOperations(t *testing.T) {
	parser, cases := loadRecorded(t, "../../sqlast/testdata/access-source.json")
	expected := []string{"", "empty", "cte", "cte", "cte", "", "form", "form", "", "catalog", "cast", "function", "function", "function", "table", "", "", "function", "form", "function", "", "", "form", "parse"}
	if len(cases) != len(expected) {
		t.Fatal("fixture schema changed")
	}
	messages := map[string]string{"empty": "empty statement", "cte": "data-changing CTEs require a reviewed change", "form": "this SQL form is unsupported for governed direct execution", "catalog": "native system catalogs are available only through filtered metadata APIs", "cast": "catalog and custom-type casts are unsupported in restricted SQL", "function": "restricted SQL permits only verified built-in pure functions", "table": "table functions and specialized table sources are unsupported in restricted SQL", "parse": parsedRequired}
	for i, c := range cases {
		t.Run(c.SQL, func(t *testing.T) {
			engine := model.Engine(c.Dialect)
			ops, e := Operations(context.Background(), parser, engine, c.SQL, nil)
			if expected[i] != "" {
				_, problem := core.AsProblem(e)
				if e == nil || problem.Message != (core.Error{Kind: map[bool]core.Kind{true: core.Invalid, false: core.Forbidden}[expected[i] == "empty"], Detail: messages[expected[i]]}).Error() {
					t.Fatal(ops, e)
				}
				return
			}
			want := []string{"db_query"}
			if i == 21 {
				want = append(want, "db_data")
			}
			if e != nil || !reflect.DeepEqual(ops, want) {
				t.Fatal(ops, e)
			}
		})
	}
}

func TestActualSourceReadProofCorpus(t *testing.T) {
	parser, _ := loadRecorded(t, "testdata/parser-documents.json")
	raw, e := os.ReadFile("testdata/source_requests.json")
	if e != nil {
		t.Fatal(e)
	}
	var requests []struct {
		Dialect sqlast.Dialect `json:"dialect"`
		SQL     string         `json:"sql"`
		Read    bool           `json:"read"`
	}
	if e = json.Unmarshal(raw, &requests); e != nil {
		t.Fatal(e)
	}
	if len(requests) != 66 {
		t.Fatal("source request obligations changed", len(requests))
	}
	for _, r := range requests {
		t.Run(r.SQL, func(t *testing.T) {
			if _, ok := parser[key(r.Dialect, r.SQL)]; !ok {
				t.Fatal("missing actual upstream parse")
			}
			got := ReadIsProvable(context.Background(), parser, model.Engine(r.Dialect), r.SQL)
			if got != r.Read {
				t.Fatal("read proof", got, "want", r.Read)
			}
		})
	}
}

type nestedFailureParser struct {
	sqlast.Parser
	outer    string
	document *sqlast.Document
	failure  error
}

func (p nestedFailureParser) Parse(_ context.Context, _ sqlast.Dialect, sql string) (*sqlast.Document, error) {
	if sql == p.outer {
		return p.document, nil
	}
	return nil, p.failure
}
func TestNestedSQLTextInfrastructureFailureNeverProvesRead(t *testing.T) {
	parser, cases := loadRecorded(t, "../../sqlast/testdata/access-source.json")
	outer := cases[12]
	doc, e := parser.Parse(context.Background(), outer.Dialect, outer.SQL)
	if e != nil {
		t.Fatal(e)
	}
	for _, failure := range []error{context.DeadlineExceeded, context.Canceled, sqlast.ErrProtocol, &sqlast.WorkerError{Kind: "resource", Message: "budget"}, &sqlast.WorkerError{Kind: "panic", Message: "panic"}} {
		if ReadIsProvable(context.Background(), nestedFailureParser{outer: outer.SQL, document: doc, failure: failure}, model.Postgres, outer.SQL) {
			t.Fatal("parser infrastructure failure upgraded SQL text to safe", failure)
		}
	}
}
