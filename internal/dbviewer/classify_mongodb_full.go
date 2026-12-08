//go:build !connectors_redis_only

package dbviewer

import (
	"strings"

	"otto/internal/dbdrivers/completion"
	"otto/internal/dbdrivers/mongodb"
	"otto/internal/dbdrivers/sqlutil"
)

func mongoStatementIsWrite(statement string) bool {
	if mongodb.LooksLikeScript(strings.TrimSpace(statement)) {
		return true
	}
	for _, part := range mongodb.SplitStatements(strings.TrimSpace(statement)) {
		if mongodb.LooksLikeSQL(part) {
			for _, span := range sqlutil.SplitStatements(part, sqlutil.Generic) {
				if !gateKeywordRead(sqlutil.FirstKeyword(span.Text)) {
					return true
				}
			}
		} else if !mongodb.StatementIsReadOnly(part) {
			return true
		}
	}
	return false
}

func mongoResolveSQLCollection(prefix, suffix string, node *string) (*string, bool) {
	if !mongodb.LooksLikeSQL(completion.CurrentStatement(prefix)) {
		return nil, false
	}
	parsed := completion.AnalyzeSQL(prefix, suffix)
	if parsed.Expect == completion.ExpectColumn {
		return mongodb.ResolveSQLCollection(parsed, node), true
	}
	return nil, true
}
