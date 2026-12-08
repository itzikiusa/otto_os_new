package sqlaccess

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/itzikiusa/otto-plugin-connectors/internal/core"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"github.com/itzikiusa/otto-plugin-connectors/internal/sqlast"
	"strings"
	"unicode"
)

const parsedRequired = "restricted execution requires a fully parsed supported SQL script"

func forbidden(s string) error { return core.Error{Kind: core.Forbidden, Detail: s} }
func dialect(engine model.Engine) (sqlast.Dialect, bool) {
	switch engine {
	case model.Mysql:
		return sqlast.Mysql, true
	case model.Postgres:
		return sqlast.Postgres, true
	}
	return "", false
}
func bodyRead(body *sqlast.BodyShape) bool {
	if body == nil {
		return false
	}
	switch body.Kind {
	case "Select":
		return !body.Into
	case "Values":
		return true
	case "Query":
		if body.Query == nil || !bodyRead(body.Query.Body) {
			return false
		}
		for _, cte := range body.Query.With {
			if cte == nil || !bodyRead(cte.Body) {
				return false
			}
		}
		return true
	case "SetOperation":
		return bodyRead(body.Left) && bodyRead(body.Right)
	}
	return false
}
func queryRead(query *sqlast.QueryShape) bool {
	if query == nil || !bodyRead(query.Body) {
		return false
	}
	for _, cte := range query.With {
		if !queryRead(cte) {
			return false
		}
	}
	return true
}
func hasOptions(raw json.RawMessage) bool {
	return len(raw) > 0 && !bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}
func executesAnalyze(raw json.RawMessage) bool {
	if !hasOptions(raw) {
		return false
	}
	var options []struct {
		Name struct {
			Value string `json:"value"`
		} `json:"name"`
	}
	if json.Unmarshal(raw, &options) != nil {
		return true
	}
	for _, o := range options {
		if strings.EqualFold(o.Name.Value, "analyze") {
			return true
		}
	}
	return false
}
func statementRead(n *sqlast.SyntaxNode) bool {
	if n == nil {
		return false
	}
	switch n.Kind {
	case "Query":
		return queryRead(n.Query)
	case "ExplainTable":
		return true
	case "Explain":
		return !n.Analyze && !executesAnalyze(n.Options) && n.StatementKind == "Query" && queryRead(n.Query)
	}
	return false
}

type statementEvents struct {
	node   *sqlast.SyntaxNode
	events []sqlast.VisitEvent
}

func topStatements(doc *sqlast.Document) ([]statementEvents, bool) {
	if doc == nil || doc.ParserVersion != sqlast.ParserVersion {
		return nil, false
	}
	out := []statementEvents{}
	current := -1
	for _, e := range doc.Visit {
		if e.Phase == "pre" && e.Hook == "statement" && e.Parent == nil {
			if e.Payload == nil {
				return nil, false
			}
			out = append(out, statementEvents{node: e.Payload})
			current = len(out) - 1
		}
		if current >= 0 && e.Phase == "pre" {
			switch e.Hook {
			case "query", "table_factor", "expr":
				if e.Payload == nil {
					return nil, false
				}
			}
			out[current].events = append(out[current].events, e)
		}
	}
	if len(out) != len(doc.Statements) {
		return nil, false
	}
	for i, s := range out {
		expected := doc.Statements[i].Kind
		switch expected {
		case "Query", "ExplainTable", "Explain", "Insert", "Update", "Delete", "Truncate", "CreateTable", "AlterTable", "CreateIndex", "Drop":
		default:
			expected = "Other"
		}
		if s.node.Kind != expected {
			return nil, false
		}
	}
	return out, true
}

// LiteralIsSQL reproduces the source two-dialect parse test. SQL-headed text
// remains potentially executable on parser infrastructure failure; only genuine
// syntax failure in both dialects establishes a harmless non-SQL argument.
func LiteralIsSQL(ctx context.Context, parser sqlast.Parser, text string) bool {
	t := strings.TrimLeftFunc(text, unicode.IsSpace)
	t = strings.TrimLeft(t, "(")
	t = strings.TrimLeftFunc(t, unicode.IsSpace)
	i := 0
	for i < len(t) && (t[i] >= 'a' && t[i] <= 'z' || t[i] >= 'A' && t[i] <= 'Z') {
		i++
	}
	head := asciiLower(t[:i])
	switch head {
	case "select", "with", "insert", "update", "delete", "merge", "values", "table", "call", "do", "copy", "create", "drop", "alter", "truncate", "grant", "revoke", "set", "explain", "lock", "vacuum", "analyze", "refresh", "notify":
	default:
		return false
	}
	if parser == nil {
		return true
	}
	for _, d := range []sqlast.Dialect{sqlast.Postgres, sqlast.Mysql} {
		doc, e := parser.Parse(ctx, d, text)
		if e != nil {
			var worker *sqlast.WorkerError
			if errors.As(e, &worker) && worker.Kind == "syntax" {
				continue
			}
			// The original parser could only fail syntactically. An added
			// process/context failure supplies no evidence that this text is
			// harmless; conservatively treat it as potentially executable.
			return true
		}
		if doc == nil {
			return true
		}
		if len(doc.Statements) > 0 {
			return true
		}
	}
	return false
}
func sideEffect(ctx context.Context, parser sqlast.Parser, e sqlast.VisitEvent) bool {
	if e.Hook != "expr" && e.Hook != "table_factor" {
		return false
	}
	n := e.Payload
	if n == nil {
		return true
	}
	call := e.Hook == "expr" && n.Kind == "Function" || e.Hook == "table_factor" && (n.Kind == "Function" || n.Kind == "Table" && n.HasArgs)
	if !call {
		return false
	}
	if FunctionHasSideEffect(n.Name) {
		return true
	}
	for _, value := range n.ArgumentValues {
		if text, ok := value.Value.StringLiteral(); ok && LiteralIsSQL(ctx, parser, text) {
			return true
		}
	}
	return false
}

// ReadIsProvable matches the legacy AST read proof. Other engines deliberately
// return true here; their independent source classifiers/native gates apply.
func ReadIsProvable(ctx context.Context, parser sqlast.Parser, engine model.Engine, sql string) bool {
	d, parsed := dialect(engine)
	if !parsed {
		return true
	}
	if parser == nil {
		return false
	}
	doc, e := parser.Parse(ctx, d, sql)
	if e != nil {
		return false
	}
	statements, ok := topStatements(doc)
	if !ok || len(statements) == 0 {
		return false
	}
	for _, s := range statements {
		if !statementRead(s.node) {
			return false
		}
		for _, event := range s.events {
			if sideEffect(ctx, parser, event) {
				return false
			}
		}
	}
	return true
}
func pureFunction(name string) bool {
	switch asciiLower(name) {
	case "count", "sum", "avg", "min", "max", "abs", "round", "floor", "ceil", "ceiling", "lower", "upper", "length", "char_length", "concat", "coalesce", "nullif", "now", "date_trunc", "date_part", "substring", "trim", "replace":
		return true
	}
	return false
}
func safeCast(name string) bool {
	base := asciiLower(name)
	if i := strings.IndexAny(base, "([ "); i >= 0 {
		base = base[:i]
	}
	switch base {
	case "text", "varchar", "character", "char", "int", "integer", "bigint", "smallint", "numeric", "decimal", "float", "double", "real", "boolean", "bool", "date", "time", "timestamp", "datetime", "json", "jsonb", "uuid", "bytea", "binary", "varbinary", "signed", "unsigned":
		return true
	}
	return false
}
func safeExpression(event sqlast.VisitEvent) error {
	switch event.Hook {
	case "query", "table_factor", "expr", "relation":
	default:
		return nil
	}
	n := event.Payload
	if n == nil && event.Hook != "relation" {
		return forbidden(parsedRequired)
	}
	switch event.Hook {
	case "query":
		if !bodyRead(n.Body) {
			return forbidden("data-changing CTEs require a reviewed change")
		}
		for _, cte := range n.With {
			if cte == nil || !bodyRead(cte.Body) {
				return forbidden("data-changing CTEs require a reviewed change")
			}
		}
	case "table_factor":
		if !(n.Kind == "Table" && !n.HasArgs || n.Kind == "Derived" || n.Kind == "NestedJoin") {
			return forbidden("table functions and specialized table sources are unsupported in restricted SQL")
		}
	case "expr":
		if n.Kind == "Function" && !pureFunction(n.Name) {
			return forbidden("restricted SQL permits only verified built-in pure functions")
		}
		if (n.Kind == "Cast" || n.Kind == "TypedString") && !safeCast(n.DataType) {
			return forbidden("catalog and custom-type casts are unsupported in restricted SQL")
		}
	case "relation":
		for _, part := range strings.Split(asciiLower(unquote(event.Display)), ".") {
			if strings.HasPrefix(part, "pg_") || part == "information_schema" || part == "mysql" || part == "sys" || part == "performance_schema" {
				return forbidden("native system catalogs are available only through filtered metadata APIs")
			}
		}
	}
	return nil
}

// Operations accounts for all supported statements in source order. Unparsed
// engines must supply their actual classifier; absent one fails closed.
func Operations(ctx context.Context, parser sqlast.Parser, engine model.Engine, sql string, unparsedWrite func(model.Engine, string) bool) ([]string, error) {
	d, parsed := dialect(engine)
	if !parsed {
		if strings.TrimSpace(sql) == "" {
			return nil, core.Error{Kind: core.Invalid, Detail: "empty statement"}
		}
		if unparsedWrite == nil {
			return nil, forbidden(parsedRequired)
		}
		if unparsedWrite(engine, sql) {
			return []string{"db_query", "db_data", "db_schema"}, nil
		}
		return []string{"db_query"}, nil
	}
	if parser == nil {
		return nil, forbidden(parsedRequired)
	}
	doc, e := parser.Parse(ctx, d, sql)
	if e != nil {
		return nil, forbidden(parsedRequired)
	}
	statements, ok := topStatements(doc)
	if !ok {
		return nil, forbidden(parsedRequired)
	}
	if len(statements) == 0 {
		return nil, core.Error{Kind: core.Invalid, Detail: "empty statement"}
	}
	ops := []string{"db_query"}
	for _, s := range statements {
		for _, event := range s.events {
			if e := safeExpression(event); e != nil {
				return nil, e
			}
		}
		op := ""
		switch n := s.node; n.Kind {
		case "Query":
			if n.Query == nil || !bodyRead(n.Query.Body) {
				return nil, forbidden("data-changing CTEs require a reviewed change")
			}
			for _, cte := range n.Query.With {
				if cte == nil || !bodyRead(cte.Body) {
					return nil, forbidden("data-changing CTEs require a reviewed change")
				}
			}
			op = "db_query"
		case "Insert", "Update", "Delete":
			op = "db_data"
		case "Truncate", "CreateTable", "AlterTable", "CreateIndex", "Drop":
			op = "db_schema"
		case "Explain":
			if !n.Analyze && !hasOptions(n.Options) && n.StatementKind == "Query" {
				op = "db_query"
			}
		}
		if op == "" {
			return nil, forbidden("this SQL form is unsupported for governed direct execution")
		}
		present := false
		for _, v := range ops {
			if v == op {
				present = true
			}
		}
		if !present {
			ops = append(ops, op)
		}
	}
	return ops, nil
}
func UnparsedReadRequires(engine model.Engine) *string {
	if _, ok := dialect(engine); ok {
		return nil
	}
	s := "db_data"
	return &s
}
