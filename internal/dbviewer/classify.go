package dbviewer

import (
	"context"
	"otto/internal/dbdrivers/model"
	"otto/internal/dbdrivers/redis"
	"otto/internal/dbdrivers/sqlaccess"
	"otto/internal/dbdrivers/sqlutil"
	"otto/internal/sqlast"
)

// StatementIsWrite preserves the source guard's conservative classification.
// It is distinct from row-returning driver routing and from resource/native
// authorization. SQL proof is delegated to the actual dialect AST policy.
func StatementIsWrite(ctx context.Context, parser sqlast.Parser, engine model.Engine, statement string) bool {
	switch engine {
	case model.Redis:
		return !redis.StatementIsReadOnly(statement)
	case model.Mongodb:
		return mongoStatementIsWrite(statement)
	case model.Mysql, model.Postgres, model.Clickhouse:
		dialect := sqlutil.Mysql
		if engine == model.Postgres {
			dialect = sqlutil.Postgres
		} else if engine == model.Clickhouse {
			dialect = sqlutil.Clickhouse
		}
		spans := sqlutil.SplitStatements(statement, dialect)
		for _, span := range spans {
			kw := sqlutil.FirstKeyword(span.Text)
			if !gateKeywordRead(kw) && !(engine == model.Clickhouse && (kw == "EXISTS" || kw == "CHECK")) {
				return true
			}
		}
		if engine == model.Mysql || engine == model.Postgres {
			for _, span := range spans {
				kw := sqlutil.FirstKeyword(span.Text)
				switch kw {
				case "SELECT", "WITH", "EXPLAIN", "DESC", "DESCRIBE":
					if !sqlaccess.ReadIsProvable(ctx, parser, engine, span.Text) {
						return true
					}
				}
			}
		}
		return false
	default:
		return true
	}
}
func gateKeywordRead(keyword string) bool {
	switch keyword {
	case "SELECT", "SHOW", "DESC", "DESCRIBE", "EXPLAIN", "WITH", "USE":
		return true
	}
	return false
}

// StatementIsWrite uses the service's actual syntax parser for HTTP audit
// classification; it grants no authority and never substitutes for Run gates.
func (s *Service) StatementIsWrite(ctx context.Context, engine model.Engine, statement string) bool {
	return StatementIsWrite(ctx, s.parser, engine, statement)
}
