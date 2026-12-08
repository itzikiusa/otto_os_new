package sqlaccess

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/itzikiusa/otto-plugin-connectors/internal/core"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"github.com/itzikiusa/otto-plugin-connectors/internal/sqlast"
	"reflect"
	"testing"
)

type fixtureParser struct {
	doc      *sqlast.Document
	err      error
	literals map[string]bool
}

func (p fixtureParser) Parse(_ context.Context, _ sqlast.Dialect, sql string) (*sqlast.Document, error) {
	if p.literals != nil {
		if p.literals[sql] {
			return &sqlast.Document{Statements: []sqlast.Statement{{Kind: "Query"}}}, nil
		}
		return nil, &sqlast.WorkerError{Kind: "syntax", Message: "fixture syntax error"}
	}
	return p.doc, p.err
}
func (fixtureParser) Tokenize(context.Context, sqlast.TokenizeRequest) (*sqlast.Tokens, error) {
	panic("policy must use AST")
}
func (fixtureParser) Format(context.Context, sqlast.FormatRequest) (string, error) {
	panic("policy must use source display")
}
func shape(kind string) *sqlast.QueryShape {
	return &sqlast.QueryShape{Body: &sqlast.BodyShape{Kind: kind}}
}
func syntaxDoc(kind string, node *sqlast.SyntaxNode, children ...sqlast.VisitEvent) *sqlast.Document {
	events := []sqlast.VisitEvent{{Phase: "pre", Hook: "statement", ID: 1, Payload: node}}
	for i, e := range children {
		e.Phase = "pre"
		e.ID = uint64(i + 2)
		parent := uint64(1)
		e.Parent = &parent
		events = append(events, e, sqlast.VisitEvent{Phase: "post", Hook: e.Hook, ID: e.ID, Parent: &parent})
	}
	events = append(events, sqlast.VisitEvent{Phase: "post", Hook: "statement", ID: 1})
	return &sqlast.Document{ParserVersion: sqlast.ParserVersion, Statements: []sqlast.Statement{{Kind: kind}}, Visit: events}
}
func TestReadProofUsesQueryShapesAndSourceExplainAsymmetry(t *testing.T) {
	for _, c := range []struct {
		kind string
		n    *sqlast.SyntaxNode
		want bool
	}{
		{"Query", &sqlast.SyntaxNode{Kind: "Query", Query: shape("Select")}, true},
		{"Query", &sqlast.SyntaxNode{Kind: "Query", Query: shape("Values")}, true},
		{"Query", &sqlast.SyntaxNode{Kind: "Query", Query: &sqlast.QueryShape{Body: &sqlast.BodyShape{Kind: "Select", Into: true}}}, false},
		{"Query", &sqlast.SyntaxNode{Kind: "Query", Query: &sqlast.QueryShape{Body: &sqlast.BodyShape{Kind: "Select"}, With: []*sqlast.QueryShape{shape("Delete")}}}, false},
		{"Query", &sqlast.SyntaxNode{Kind: "Query", Query: &sqlast.QueryShape{Body: &sqlast.BodyShape{Kind: "SetOperation", Left: &sqlast.BodyShape{Kind: "Select"}, Right: &sqlast.BodyShape{Kind: "Values"}}}}, true},
		{"ExplainTable", &sqlast.SyntaxNode{Kind: "ExplainTable"}, true},
		{"Explain", &sqlast.SyntaxNode{Kind: "Explain", StatementKind: "Query", Query: shape("Select"), Options: json.RawMessage(`[]`)}, true},
		{"Explain", &sqlast.SyntaxNode{Kind: "Explain", StatementKind: "Query", Query: shape("Select"), Options: json.RawMessage(`[{"name":{"value":"ANALYZE"},"arg":false}]`)}, false},
		{"Explain", &sqlast.SyntaxNode{Kind: "Explain", Analyze: true, StatementKind: "Query", Query: shape("Select")}, false},
		{"Insert", &sqlast.SyntaxNode{Kind: "Insert"}, false},
	} {
		p := fixtureParser{doc: syntaxDoc(c.kind, c.n)}
		if got := ReadIsProvable(context.Background(), p, model.Postgres, "fixture"); got != c.want {
			t.Fatal(c, got)
		}
	}
	if ReadIsProvable(context.Background(), nil, model.Mysql, "SELECT 1") {
		t.Fatal("absent parser")
	}
	if ReadIsProvable(context.Background(), fixtureParser{err: errors.New("syntax")}, model.Postgres, "SELECT") {
		t.Fatal("syntax")
	}
	if !ReadIsProvable(context.Background(), nil, model.Clickhouse, "anything") {
		t.Fatal("source nonparsed proof behavior")
	}
}
func TestGovernedOperationsAndExactVisitorErrors(t *testing.T) {
	for _, c := range []struct {
		kind string
		op   string
	}{{"Insert", "db_data"}, {"Update", "db_data"}, {"Delete", "db_data"}, {"Truncate", "db_schema"}, {"CreateTable", "db_schema"}, {"AlterTable", "db_schema"}, {"CreateIndex", "db_schema"}, {"Drop", "db_schema"}} {
		p := fixtureParser{doc: syntaxDoc(c.kind, &sqlast.SyntaxNode{Kind: c.kind})}
		ops, e := Operations(context.Background(), p, model.Postgres, "fixture", nil)
		if e != nil || !reflect.DeepEqual(ops, []string{"db_query", c.op}) {
			t.Fatal(ops, e)
		}
	}
	for _, c := range []struct {
		event   sqlast.VisitEvent
		message string
	}{
		{sqlast.VisitEvent{Hook: "query", Payload: &sqlast.SyntaxNode{Body: &sqlast.BodyShape{Kind: "Delete"}}}, "data-changing CTEs require a reviewed change"},
		{sqlast.VisitEvent{Hook: "table_factor", Payload: &sqlast.SyntaxNode{Kind: "Table", HasArgs: true}}, "table functions and specialized table sources are unsupported in restricted SQL"},
		{sqlast.VisitEvent{Hook: "expr", Payload: &sqlast.SyntaxNode{Kind: "Function", Name: "set_config"}}, "restricted SQL permits only verified built-in pure functions"},
		{sqlast.VisitEvent{Hook: "expr", Payload: &sqlast.SyntaxNode{Kind: "Cast", DataType: "dangerous_type"}}, "catalog and custom-type casts are unsupported in restricted SQL"},
		{sqlast.VisitEvent{Hook: "relation", Display: `"pg_catalog"."pg_class"`, Payload: &sqlast.SyntaxNode{}}, "native system catalogs are available only through filtered metadata APIs"},
	} {
		p := fixtureParser{doc: syntaxDoc("Query", &sqlast.SyntaxNode{Kind: "Query", Query: shape("Select")}, c.event)}
		_, e := Operations(context.Background(), p, model.Postgres, "fixture", nil)
		var domain core.Error
		if !errors.As(e, &domain) || domain.Kind != core.Forbidden || domain.Detail != c.message {
			t.Fatal(e)
		}
	}
	// Some(empty options) is accepted by legacy proof but rejected by operations.
	p := fixtureParser{doc: syntaxDoc("Explain", &sqlast.SyntaxNode{Kind: "Explain", Query: shape("Select"), StatementKind: "Query", Options: json.RawMessage(`[]`)})}
	if _, e := Operations(context.Background(), p, model.Postgres, "fixture", nil); e == nil {
		t.Fatal("EXPLAIN options erased")
	}
}
func TestLiteralSQLDetectionUsesActualParseAndSourceValueVariants(t *testing.T) {
	p := fixtureParser{literals: map[string]bool{"SELECT 1": true, "((SELECT 1))": true, "UPDATE t SET x=1": true}}
	for _, c := range []struct {
		s    string
		want bool
	}{{"SELECT 1", true}, {"((SELECT 1))", true}, {"UPDATE t SET x=1", true}, {"Select, then confirm", false}, {"update", false}, {"ordinary", false}} {
		if got := LiteralIsSQL(context.Background(), p, c.s); got != c.want {
			t.Fatal(c, got)
		}
	}
}

func TestSourceUnparsedOperationsRequireActualClassifier(t *testing.T) {
	for _, c := range []struct {
		engine model.Engine
		sql    string
		write  bool
	}{{model.Redis, "GET k", false}, {model.Redis, "SET k v", true}, {model.Mongodb, "db.users.find({})", false}, {model.Mongodb, "db.users.deleteOne({})", true}, {model.Clickhouse, "SELECT 1", false}, {model.Clickhouse, "DROP TABLE t", true}} {
		called := false
		ops, e := Operations(context.Background(), nil, c.engine, c.sql, func(engine model.Engine, sql string) bool {
			called = true
			if engine != c.engine || sql != c.sql {
				t.Fatal(engine, sql)
			}
			return c.write
		})
		want := []string{"db_query"}
		if c.write {
			want = append(want, "db_data", "db_schema")
		}
		if e != nil || !called || !reflect.DeepEqual(ops, want) {
			t.Fatal(ops, e)
		}
		if required := UnparsedReadRequires(c.engine); required == nil || *required != "db_data" {
			t.Fatal(required)
		}
	}
	if UnparsedReadRequires(model.Mysql) != nil || UnparsedReadRequires(model.Postgres) != nil {
		t.Fatal("parsed engine authority changed")
	}
	if _, e := Operations(context.Background(), nil, model.Redis, "   ", nil); e == nil {
		t.Fatal("empty")
	}
	if _, e := Operations(context.Background(), nil, model.Redis, "GET k", nil); e == nil {
		t.Fatal("missing native classifier silently accepted")
	}
}
