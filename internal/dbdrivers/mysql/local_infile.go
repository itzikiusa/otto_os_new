package mysql

import (
	"context"
	"errors"
	"io"
	"os"
	"otto/internal/core"
	"otto/internal/dbdrivers/sqlutil"
	"otto/internal/sqlast"
	"strings"
)

func localInfileTokens(ctx context.Context, parser sqlast.Parser, statement string, noBackslash bool) ([]sqlast.Token, bool, error) {
	return sqlutil.MySQLLocalInfileTokens(ctx, parser, statement, noBackslash)
}

// RequiresLocalInfile delegates to sqlutil.MySQLRequiresLocalInfile so callers
// outside the mysql driver package need not import go-sql-driver/mysql.
func RequiresLocalInfile(ctx context.Context, parser sqlast.Parser, statement string) (bool, error) {
	return sqlutil.MySQLRequiresLocalInfile(ctx, parser, statement)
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
