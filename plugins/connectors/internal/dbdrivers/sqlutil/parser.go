package sqlutil

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/sqlaccess"
	"github.com/itzikiusa/otto-plugin-connectors/internal/sqlast"
	"strconv"
	"strings"
	"unicode"
)

var ErrParserUnavailable = errors.New("SQL syntax parser is unavailable")

func lexicalFailure(e error) bool {
	var worker *sqlast.WorkerError
	return errors.As(e, &worker) && worker.Kind == "tokenize"
}
func parserTokens(ctx context.Context, p sqlast.Parser, d sqlast.Dialect, sql string) (*sqlast.Tokens, error) {
	if p == nil {
		return nil, ErrParserUnavailable
	}
	tokens, e := p.Tokenize(ctx, sqlast.TokenizeRequest{Dialect: d, SQL: sql, Unescape: true, RetainPartial: false})
	if e != nil {
		return nil, e
	}
	if tokens == nil || tokens.ParserVersion != sqlast.ParserVersion {
		return nil, sqlast.ErrProtocol
	}
	if tokens.LexError != nil {
		return nil, tokens.LexError
	}
	return tokens, nil
}
func singleLineComment(token sqlast.Token) bool {
	if token.Kind != "Whitespace" {
		return false
	}
	var whitespace map[string]json.RawMessage
	if json.Unmarshal(token.Payload, &whitespace) != nil {
		return false
	}
	return whitespace["SingleLineComment"] != nil
}

// InjectRowLimitWithParser uses the pinned GenericDialect tokenizer exactly as
// the source paging path. Syntax errors leave SQL unchanged; worker failures
// propagate, never silently downgrade to the hand-written lexical scanner.
func InjectRowLimitWithParser(ctx context.Context, p sqlast.Parser, statement string, limit uint64, offset *uint64) (RowLimit, error) {
	unchanged := RowLimit{statement, false}
	trimmed := strings.TrimRightFunc(strings.TrimRight(strings.TrimSpace(statement), ";"), unicode.IsSpace)
	head := StripLeadingComments(strings.ToLower(trimmed))
	first := FirstKeyword(head)
	if first != "SELECT" && first != "WITH" && !strings.HasPrefix(head, "(") {
		return unchanged, nil
	}
	if strings.Contains(trimmed, ";") {
		return unchanged, nil
	}
	tokens, e := parserTokens(ctx, p, sqlast.Generic, trimmed)
	if e != nil {
		if lexicalFailure(e) {
			return unchanged, nil
		}
		return unchanged, e
	}
	skip := "|LIMIT|FETCH|OFFSET|FORMAT|SETTINGS|INTO|FOR|UNION|INTERSECT|EXCEPT|LOCK|UPDATE|DELETE|INSERT|MERGE|"
	for _, t := range tokens.Tokens {
		w := t.Token.Word
		if w != nil && w.QuoteStyle == nil && (strings.Contains(w.Value, "#") || strings.Contains(skip, "|"+strings.ToUpper(w.Value)+"|")) {
			return unchanged, nil
		}
	}
	separator := " "
	if len(tokens.Tokens) > 0 && singleLineComment(tokens.Tokens[len(tokens.Tokens)-1].Token) {
		separator = "\n"
	}
	sql := trimmed + separator + "LIMIT " + strconv.FormatUint(limit, 10)
	if offset != nil && *offset > 0 {
		sql += " OFFSET " + strconv.FormatUint(*offset, 10)
	}
	return RowLimit{sql, true}, nil
}

// ReadClassWithParser preserves source run-result routing. This never grants
// write permission: PG WITH can write and still returns rows. MySQL WITH uses
// the legacy AST proof and CH requires the complete pinned CH tokenization.
func ReadClassWithParser(ctx context.Context, p sqlast.Parser, d Dialect, sql string) (ReadClass, error) {
	if d != Clickhouse {
		return ReadClassOf(d, sql, func(Dialect, string) bool { return sqlaccess.ReadIsProvable(ctx, p, model.Mysql, sql) }), nil
	}
	tokens, e := parserTokens(ctx, p, sqlast.Clickhouse, sql)
	if e != nil {
		if lexicalFailure(e) {
			return Unknown, nil
		}
		return Unknown, e
	}
	for _, t := range tokens.Tokens {
		if t.Token.Kind == "Whitespace" || t.Token.Kind == "LParen" {
			continue
		}
		if t.Token.Word == nil || t.Token.Word.QuoteStyle != nil {
			return Unknown, nil
		}
		keyword := strings.ToUpper(t.Token.Word.Value)
		if strings.Contains("|SELECT|SHOW|DESC|DESCRIBE|EXPLAIN|WITH|EXISTS|CHECK|KILL|BACKUP|RESTORE|", "|"+keyword+"|") {
			return Read, nil
		}
		return Write, nil
	}
	return Unknown, nil
}
