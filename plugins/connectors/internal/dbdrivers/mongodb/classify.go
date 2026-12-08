package mongodb

import (
	"context"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/completion"
)

// SplitStatements is shared with the host write gate so it classifies exactly
// the same top-level pieces as the native executor, including comments/quotes.
func SplitStatements(statement string) []string { return splitStatements(statement) }

// StatementIsReadOnly classifies one already-split native Mongo statement by
// its resolved parsed operation. False includes unsupported shell expressions;
// it neither authorizes execution nor proves a credential's native privileges.
func StatementIsReadOnly(statement string) bool { return statementIsReadOnly(statement) }

// LooksLikeScript preserves the source's boundary recognizer. All such inputs
// remain writes for host policy, even if a particular shell body only reads.
func LooksLikeScript(statement string) bool { return looksLikeScript(statement) }

// TranslateSQL uses the injected source AST parser; it never executes SQL or
// JavaScript. Hosts may feed its normalized output to the native classifier.
func (d *Driver) TranslateSQL(ctx context.Context, statement string) (string, error) {
	return translateSQL(ctx, d.parser, statement)
}

// LooksLikeSQL shares the executor's source SQL boundary recognizer with host
// write policy. Recognition alone does not validate or authorize the SQL.
func LooksLikeSQL(statement string) bool { return looksLikeSQL(statement) }

// ResolveSQLCollection shares the source alias/table/node precedence with the
// host enforced-completion path without exposing a native client or session.
func ResolveSQLCollection(ctx completion.SQLContext, node *string) *string {
	return resolveSQLCollection(ctx, node)
}
