package sqlutil

import (
	"context"
	"strings"

	"otto/internal/core"
	"otto/internal/sqlast"
)

func MySQLLocalInfileTokens(ctx context.Context, parser sqlast.Parser, statement string, noBackslash bool) ([]sqlast.Token, bool, error) {
	if parser == nil {
		return nil, false, core.Error{Kind: core.Upstream, Detail: "mysql: " + ErrParserUnavailable.Error()}
	}
	dialect := sqlast.Mysql
	if noBackslash {
		dialect = sqlast.Generic
	}
	tokens, e := parser.Tokenize(ctx, sqlast.TokenizeRequest{Dialect: dialect, SQL: statement, Unescape: false, RetainPartial: true})
	if e != nil {
		return nil, false, core.Error{Kind: core.Upstream, Detail: "mysql: " + e.Error()}
	}
	if tokens == nil || tokens.ParserVersion != sqlast.ParserVersion {
		return nil, false, core.Error{Kind: core.Upstream, Detail: "mysql: " + sqlast.ErrProtocol.Error()}
	}
	if tokens.LexError != nil && tokens.LexError.Kind != "tokenize" {
		return nil, false, core.Error{Kind: core.Upstream, Detail: "mysql: " + tokens.LexError.Error()}
	}
	filtered := []sqlast.Token{}
	for _, t := range tokens.Tokens {
		if t.Token.Kind != "Whitespace" {
			filtered = append(filtered, t.Token)
		}
	}
	i := 0
	word := func(expected string) bool {
		if i >= len(filtered) {
			return false
		}
		t := filtered[i]
		i++
		return t.Kind == "Word" && t.Word != nil && t.Word.QuoteStyle == nil && strings.EqualFold(t.Word.Value, expected)
	}
	if !word("LOAD") {
		return nil, false, nil
	}
	if i >= len(filtered) {
		return nil, false, nil
	}
	kind := filtered[i]
	if kind.Kind != "Word" || kind.Word == nil || kind.Word.QuoteStyle != nil || (!strings.EqualFold(kind.Word.Value, "DATA") && !strings.EqualFold(kind.Word.Value, "XML")) {
		return nil, false, nil
	}
	i++
	if i < len(filtered) && filtered[i].Kind == "Word" && filtered[i].Word != nil && filtered[i].Word.QuoteStyle == nil && (strings.EqualFold(filtered[i].Word.Value, "LOW_PRIORITY") || strings.EqualFold(filtered[i].Word.Value, "CONCURRENT")) {
		i++
	}
	if !word("LOCAL") || !word("INFILE") {
		return nil, false, nil
	}
	return filtered[i:], true, nil
}

// MySQLRequiresLocalInfile recognizes source MySQL LOCAL INFILE syntax using
// the pinned tokenizer across single or multi-statement scripts without importing
// go-sql-driver/mysql.
func MySQLRequiresLocalInfile(ctx context.Context, parser sqlast.Parser, statement string) (bool, error) {
	_, matched, e := MySQLLocalInfileTokens(ctx, parser, statement, false)
	if e != nil || matched {
		return matched, e
	}
	for _, span := range SplitStatements(statement, Mysql) {
		_, matched, e = MySQLLocalInfileTokens(ctx, parser, span.Text, false)
		if e != nil || matched {
			return matched, e
		}
	}
	return false, nil
}
