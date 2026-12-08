package clickhouse

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"github.com/itzikiusa/otto-plugin-connectors/internal/sqlast"
	"strconv"
	"strings"
	"unicode"
)

type transport uint8

const (
	transportHTTP transport = iota
	transportNative
)

func isNativePort(port uint16) bool { return port%10000 == 9000 || port%10000 == 9440 }
func transportFor(cfg model.Config) transport {
	if explicit := cfg.ParamString("transport"); explicit != nil {
		if strings.EqualFold(*explicit, "native") {
			return transportNative
		}
		if strings.EqualFold(*explicit, "http") {
			return transportHTTP
		}
	}
	port := cfg.Port
	var original uint64
	if raw := cfg.Params["__tunnel_port"]; len(raw) > 0 && json.Unmarshal(raw, &original) == nil {
		port = uint16(original)
	}
	if isNativePort(port) {
		return transportNative
	}
	return transportHTTP
}
func hostPort(host string, port uint16) string {
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	return net.JoinHostPort(host, strconv.Itoa(int(port)))
}
func escape(text string) string {
	return strings.ReplaceAll(strings.ReplaceAll(text, `\`, `\\`), "'", "''")
}
func escapeIdentifier(text string) string {
	return strings.ReplaceAll(strings.ReplaceAll(text, `\`, `\\`), "`", "``")
}
func spanOffset(sql string, location sqlast.Location) (int, bool) {
	line, col := uint64(1), uint64(1)
	for offset, r := range sql {
		if line == location.Line && col == location.Column {
			return offset, true
		}
		if r == '\n' {
			line++
			col = 1
		} else {
			col++
		}
	}
	if line == location.Line && col == location.Column {
		return len(sql), true
	}
	return 0, false
}
func outputFormatSQL(ctx context.Context, parser sqlast.Parser, sql, format string) (string, error) {
	sql = strings.TrimRight(strings.TrimRightFunc(sql, unicode.IsSpace), ";")
	fallback := sql + "\nFORMAT " + format
	if parser == nil {
		return "", errors.New("clickhouse: SQL syntax parser is unavailable")
	}
	tokens, e := parser.Tokenize(ctx, sqlast.TokenizeRequest{Dialect: sqlast.Clickhouse, SQL: sql, Unescape: true, RetainPartial: false})
	if e != nil {
		var worker *sqlast.WorkerError
		if errors.As(e, &worker) && worker != nil && worker.Kind == "tokenize" {
			return fallback, nil
		}
		return "", e
	}
	if tokens == nil || tokens.ParserVersion != sqlast.ParserVersion {
		return "", sqlast.ErrProtocol
	}
	if tokens.LexError != nil {
		return fallback, nil
	}
	significant := []sqlast.TokenWithSpan{}
	for _, token := range tokens.Tokens {
		if token.Token.Kind != "Whitespace" {
			significant = append(significant, token)
		}
	}
	depth := 0
	for i, token := range significant {
		switch token.Token.Kind {
		case "LParen":
			depth++
			continue
		case "RParen":
			depth = max(0, depth-1)
			continue
		}
		word := token.Token.Word
		if depth != 0 || word == nil || word.QuoteStyle != nil || !strings.EqualFold(word.Value, "FORMAT") || i == 0 || i+1 >= len(significant) {
			continue
		}
		name := significant[i+1]
		if name.Token.Word == nil || name.Token.Word.QuoteStyle != nil {
			continue
		}
		previous := significant[i-1].Token
		switch previous.Kind {
		case "Word", "RParen", "RBracket", "Number", "SingleQuotedString":
		default:
			continue
		}
		if previous.Word != nil {
			switch previous.Word.Keyword {
			case "AS", "SELECT", "FROM", "JOIN":
				continue
			}
		}
		if i+2 < len(significant) {
			next := significant[i+2].Token
			if next.Word == nil || !strings.EqualFold(next.Word.Value, "SETTINGS") {
				continue
			}
		}
		if offset, ok := spanOffset(sql, name.Span.Start); ok {
			end := offset + len(name.Display)
			if end <= len(sql) {
				return sql[:offset] + format + sql[end:], nil
			}
		}
	}
	return fallback, nil
}
