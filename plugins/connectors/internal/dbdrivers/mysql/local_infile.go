package mysql

import (
	"context"
	"errors"
	"io"
	"os"
	"github.com/itzikiusa/otto-plugin-connectors/internal/core"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/sqlutil"
	"github.com/itzikiusa/otto-plugin-connectors/internal/sqlast"
	"strings"
)

func localInfileTokens(ctx context.Context, parser sqlast.Parser, statement string, noBackslash bool) ([]sqlast.Token, bool, error) {
	if parser == nil {
		return nil, false, upstream(sqlutil.ErrParserUnavailable)
	}
	dialect := sqlast.Mysql
	if noBackslash {
		dialect = sqlast.Generic
	}
	tokens, e := parser.Tokenize(ctx, sqlast.TokenizeRequest{Dialect: dialect, SQL: statement, Unescape: false, RetainPartial: true})
	if e != nil {
		return nil, false, upstream(e)
	}
	if tokens == nil || tokens.ParserVersion != sqlast.ParserVersion {
		return nil, false, upstream(sqlast.ErrProtocol)
	}
	// Source keeps tokens preceding a lexical error. This is essential when
	// statement escaping depends on a SQL mode changed earlier in the script.
	if tokens.LexError != nil && tokens.LexError.Kind != "tokenize" {
		return nil, false, upstream(tokens.LexError)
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
	i++
	if kind.Word == nil || kind.Word.QuoteStyle != nil || (!strings.EqualFold(kind.Word.Value, "DATA") && !strings.EqualFold(kind.Word.Value, "XML")) {
		return nil, false, nil
	}
	if i < len(filtered) {
		t := filtered[i]
		if t.Word != nil && t.Word.QuoteStyle == nil && (strings.EqualFold(t.Word.Value, "LOW_PRIORITY") || strings.EqualFold(t.Word.Value, "CONCURRENT")) {
			i++
		}
	}
	if !word("LOCAL") || !word("INFILE") {
		return nil, false, nil
	}
	return filtered[i:], true, nil
}

// RequiresLocalInfile recognizes source MySQL LOCAL INFILE syntax using the
// pinned tokenizer, retaining tokens before a lexical error.
func RequiresLocalInfile(ctx context.Context, parser sqlast.Parser, statement string) (bool, error) {
	_, matched, e := localInfileTokens(ctx, parser, statement, false)
	if e != nil || matched {
		return matched, e
	}
	for _, span := range sqlutil.SplitStatements(statement, sqlutil.Mysql) {
		_, matched, e = localInfileTokens(ctx, parser, span.Text, false)
		if e != nil || matched {
			return matched, e
		}
	}
	return false, nil
}
func decodeMySQLFilename(value string, quote rune, noBackslash bool) string {
	chars := []rune(value)
	var out strings.Builder
	for i := 0; i < len(chars); i++ {
		ch := chars[i]
		if ch == quote && i+1 < len(chars) && chars[i+1] == quote {
			i++
			out.WriteRune(ch)
		} else if ch == '\\' && !noBackslash && i+1 < len(chars) {
			i++
			v := chars[i]
			switch v {
			case '0':
				v = 0
			case 'b':
				v = '\b'
			case 'n':
				v = '\n'
			case 'r':
				v = '\r'
			case 't':
				v = '\t'
			case 'Z':
				v = 0x1a
			case '%', '_':
				out.WriteRune('\\')
			}
			out.WriteRune(v)
		} else {
			out.WriteRune(ch)
		}
	}
	return out.String()
}

type localInfileConnection interface {
	NoBackslashEscapes() bool
	AuthorizeLocalInfile(string, []byte) error
}

func authorizeLocalInfile(ctx context.Context, parser sqlast.Parser, raw any, statement string, authorized bool) error {
	_, matched, e := localInfileTokens(ctx, parser, statement, false)
	if e != nil {
		return e
	}
	if !matched {
		return nil
	}
	if !authorized {
		return core.Error{Kind: core.Forbidden, Detail: "LOCAL INFILE requires authorized access to files on the Otto host"}
	}
	conn, ok := raw.(localInfileConnection)
	if !ok {
		return upstream(errors.New("native MySQL connection-local file authority unavailable"))
	}
	tokens, _, e := localInfileTokens(ctx, parser, statement, conn.NoBackslashEscapes())
	if e != nil {
		return e
	}
	filename := ""
	literal := false
	if len(tokens) > 0 {
		t := tokens[0]
		switch t.Kind {
		case "SingleQuotedString":
			if t.Text != nil {
				filename = decodeMySQLFilename(*t.Text, '\'', conn.NoBackslashEscapes())
				literal = true
			}
		case "DoubleQuotedString":
			if t.Text != nil {
				filename = decodeMySQLFilename(*t.Text, '"', conn.NoBackslashEscapes())
				literal = true
			}
		case "Word":
			if t.Word != nil && t.Word.QuoteStyle != nil && *t.Word.QuoteStyle == "\"" {
				filename = decodeMySQLFilename(t.Word.Value, '"', conn.NoBackslashEscapes())
				literal = true
			}
		}
	}
	if !literal {
		return invalid("LOAD DATA LOCAL INFILE requires a literal filename")
	}
	file, e := os.Open(filename)
	if e != nil {
		return upstream(errors.New("open LOCAL INFILE: " + e.Error()))
	}
	defer file.Close()
	stat, e := file.Stat()
	if e != nil {
		return upstream(e)
	}
	const maxBytes = 100 * 1024 * 1024
	if !stat.Mode().IsRegular() || stat.Size() < 0 || stat.Size() > maxBytes {
		return invalid("LOCAL INFILE requires a regular file no larger than 100 MiB")
	}
	data := make([]byte, 0, int(stat.Size())+1)
	defer func() { clear(data) }()
	chunk := make([]byte, 32*1024)
	defer clear(chunk)
	for {
		if e = ctx.Err(); e != nil {
			return e
		}
		remaining := maxBytes + 1 - len(data)
		n, readErr := file.Read(chunk[:min(len(chunk), remaining)])
		data = append(data, chunk[:n]...)
		if len(data) > maxBytes {
			return invalid("LOCAL INFILE exceeds 100 MiB")
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return upstream(readErr)
		}
	}
	return conn.AuthorizeLocalInfile(filename, data)
}
