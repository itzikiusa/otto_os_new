package dbviewer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"

	"otto/internal/dbdrivers/model"
	"otto/internal/sqlast"
)

type upstreamParse struct {
	Dialect sqlast.Dialect      `json:"dialect"`
	SQL     string              `json:"sql"`
	Result  json.RawMessage     `json:"result"`
	Error   *sqlast.WorkerError `json:"error"`
}
type sourceParserFixture map[string]upstreamParse

func (p sourceParserFixture) Parse(_ context.Context, d sqlast.Dialect, s string) (*sqlast.Document, error) {
	c, ok := p[string(d)+"\x00"+s]
	if !ok {
		return nil, fmt.Errorf("unrecorded source parse")
	}
	if c.Error != nil {
		return nil, c.Error
	}
	return sqlast.DecodeDocument(c.Result)
}
func (sourceParserFixture) Tokenize(context.Context, sqlast.TokenizeRequest) (*sqlast.Tokens, error) {
	panic("write guard invoked tokenizer instead of AST proof")
}
func (sourceParserFixture) Format(context.Context, sqlast.FormatRequest) (string, error) {
	panic("write guard invoked formatter")
}
func loadSourceParser(t *testing.T) sourceParserFixture {
	t.Helper()
	raw := mustValue(os.ReadFile("../dbdrivers/sqlaccess/testdata/parser-documents.json"))
	var data struct {
		Cases []upstreamParse `json:"cases"`
	}
	mustOK(t, json.Unmarshal(raw, &data))
	p := sourceParserFixture{}
	for _, c := range data.Cases {
		p[string(c.Dialect)+"\x00"+c.SQL] = c
	}
	return p
}

type failedSourceParser struct{ sqlast.Parser }

func (failedSourceParser) Parse(context.Context, sqlast.Dialect, string) (*sqlast.Document, error) {
	return nil, errors.New("fixture parser unavailable")
}
func TestSourceWriteGateASTProofAndDistinctRunRouting(t *testing.T) {
	p := loadSourceParser(t)
	ctx := context.Background()
	for _, tc := range []struct {
		engine model.Engine
		sql    string
		write  bool
	}{
		{model.Mysql, "SELECT 1", false}, {model.Postgres, "SELECT 1", false},
		{model.Postgres, "SELECT 1 INTO shop.new_table", true}, {model.Postgres, "WITH gone AS (DELETE FROM orders RETURNING *) SELECT * FROM gone", true},
		{model.Postgres, "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE usename = current_user", true},
		{model.Postgres, "EXPLAIN SELECT 1", false}, {model.Postgres, "EXPLAIN ANALYZE SELECT 1", true},
		{model.Postgres, "SHOW search_path", false}, {model.Mysql, "USE app", false},
		{model.Postgres, "VALUES (1)", true}, {model.Postgres, "TABLE t", true}, {model.Clickhouse, "KILL QUERY WHERE 1", true}, {model.Clickhouse, "BACKUP TABLE t TO Disk('x')", true},
		{model.Clickhouse, "EXISTS TABLE t", false}, {model.Clickhouse, "CHECK TABLE t", false}, {model.Clickhouse, "SELECT ';'; DROP TABLE t", true},
		{model.Clickhouse, "SELECT ';'", false}, {model.Clickhouse, "(SELECT 1)", true}, {model.Mysql, "-- only comment", false},
		{model.Postgres, "/* only comment */", false},
	} {
		t.Run(string(tc.engine)+"/"+tc.sql, func(t *testing.T) {
			if got := StatementIsWrite(ctx, p, tc.engine, tc.sql); got != tc.write {
				t.Fatalf("write=%t want %t", got, tc.write)
			}
		})
	}
	if !StatementIsWrite(ctx, failedSourceParser{}, model.Postgres, "SELECT 1") {
		t.Fatal("parser failure became read")
	}
}
func TestSourceWriteGateNativeDispatchMatchesExecutorBoundaries(t *testing.T) {
	for _, tc := range []struct {
		engine model.Engine
		sql    string
		write  bool
	}{
		{model.Redis, "GET fixture", false}, {model.Redis, "KEYS *", false}, {model.Redis, "GET fixture\nSET fixture value", true}, {model.Redis, "EVAL 'return 1' 0", true},
		{model.Mongodb, `db.c.find({})`, false}, {model.Mongodb, `db.c.find({});db.c.deleteMany({})`, true},
		{model.Mongodb, `db.c.find({note: ".deleteMany()"})`, false}, {model.Mongodb, `const x=db.c.find({});print(x)`, true},
		{model.Mongodb, "SELECT * FROM c", false}, {model.Mongodb, "SELECT * FROM c; DELETE FROM c", true},
	} {
		t.Run(string(tc.engine)+"/"+tc.sql, func(t *testing.T) {
			if got := StatementIsWrite(context.Background(), nil, tc.engine, tc.sql); got != tc.write {
				t.Fatalf("write=%t want %t", got, tc.write)
			}
		})
	}
}
