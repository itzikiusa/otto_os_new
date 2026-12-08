// Package sqlutil contains source-compatible SQL lexical helpers. Splitting is
// not a read-only proof: authorization must use a dialect AST plus native guard.
package sqlutil

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

type Dialect uint8

const (
	Generic Dialect = iota
	Mysql
	Postgres
	Clickhouse
)

type StatementSpan struct {
	Text       string
	Start, End int
}
type Scanner struct {
	sql       string
	dialect   Dialect
	delimiter string
	offset    int
}

func NewScanner(sql string, dialect Dialect) *Scanner {
	return &Scanner{sql: sql, dialect: dialect, delimiter: ";"}
}
func SplitStatements(sql string, dialect Dialect) []StatementSpan {
	out := []StatementSpan{}
	s := NewScanner(sql, dialect)
	for {
		v, ok := s.Next(false)
		if !ok {
			return out
		}
		out = append(out, v)
	}
}
func (s *Scanner) HasMore(noBackslashEscapes bool) bool {
	offset, delimiter := s.offset, s.delimiter
	_, more := s.Next(noBackslashEscapes)
	s.offset, s.delimiter = offset, delimiter
	return more
}

// Next uses the current MySQL server mode, which may change after each previous
// statement. Offsets are UTF-8 bytes, exactly slicing the original input.
func (s *Scanner) Next(noBackslashEscapes bool) (StatementSpan, bool) {
	const (
		normal = iota
		single
		double
		backtick
		lineComment
		blockComment
		dollar
	)
	state, start, end := normal, -1, 0
	tag := ""
	sql := s.sql
	escapes := s.dialect == Generic || s.dialect == Clickhouse || (s.dialect == Mysql && !noBackslashEscapes)
	mark := func(a, b int) {
		if start < 0 {
			start = a
		}
		end = b
	}
	for i := s.offset; i < len(sql); {
		ch, size := utf8.DecodeRuneInString(sql[i:])
		ce := i + size
		switch state {
		case normal:
			if s.dialect == Mysql && start < 0 && (ch == 'd' || ch == 'D') {
				lineStart := strings.LastIndex(sql[:i], "\n") + 1
				if strings.TrimSpace(sql[lineStart:i]) == "" {
					lineEnd := len(sql)
					if j := strings.IndexByte(sql[i:], '\n'); j >= 0 {
						lineEnd = i + j
					}
					line := sql[i:lineEnd]
					j := strings.IndexFunc(line, unicode.IsSpace)
					if j >= 0 && strings.EqualFold(line[:j], "delimiter") {
						value := strings.TrimSpace(line[j:])
						quoted := len(value) >= 2 && (value[0] == '\'' || value[0] == '"' || value[0] == '`') && value[0] == value[len(value)-1]
						if quoted {
							value = value[1 : len(value)-1]
						}
						if value != "" && (quoted || strings.IndexFunc(value, unicode.IsSpace) < 0) {
							s.delimiter = value
							i = lineEnd
							continue
						}
					}
				}
			}
			if strings.HasPrefix(sql[i:], s.delimiter) {
				i += len(s.delimiter)
				if start >= 0 {
					s.offset = i
					return StatementSpan{sql[start:end], start, end}, true
				}
				continue
			}
			if strings.HasPrefix(sql[i:], "--") {
				state = lineComment
				i += 2
				continue
			}
			if ch == '#' && s.dialect == Mysql {
				state = lineComment
				i = ce
				continue
			}
			if strings.HasPrefix(sql[i:], "/*") {
				state = blockComment
				i += 2
				continue
			}
			if ch == '\'' {
				mark(i, ce)
				state = single
				i = ce
				continue
			}
			if ch == '"' {
				mark(i, ce)
				state = double
				i = ce
				continue
			}
			if ch == '`' && (s.dialect == Mysql || s.dialect == Clickhouse) {
				mark(i, ce)
				state = backtick
				i = ce
				continue
			}
			if ch == '$' && s.dialect == Postgres {
				if opener, after, ok := openDollar(sql, i); ok {
					mark(i, after)
					tag = opener
					state = dollar
					i = after
					continue
				}
			}
			if !unicode.IsSpace(ch) {
				mark(i, ce)
			}
			i = ce
		case single, double, backtick:
			backslash := escapes && (state == single || state == double) || (state == backtick && s.dialect == Clickhouse)
			mark(i, ce)
			if ch == '\\' && backslash {
				i = ce
				if i < len(sql) {
					_, n := utf8.DecodeRuneInString(sql[i:])
					mark(i, i+n)
					i += n
				}
				continue
			}
			if state == single && ch == '\'' || state == double && ch == '"' || state == backtick && ch == '`' {
				state = normal
			}
			i = ce
		case lineComment:
			if ch == '\n' {
				state = normal
			}
			i = ce
		case blockComment:
			if strings.HasPrefix(sql[i:], "*/") {
				state = normal
				i += 2
			} else {
				i = ce
			}
		case dollar:
			if ch == '$' && strings.HasPrefix(sql[i:], tag) {
				mark(i, i+len(tag))
				state = normal
				i += len(tag)
			} else {
				mark(i, ce)
				i = ce
			}
		}
	}
	s.offset = len(sql)
	if start >= 0 {
		return StatementSpan{sql[start:end], start, end}, true
	}
	return StatementSpan{}, false
}
func openDollar(sql string, i int) (string, int, bool) {
	for j := i + 1; j < len(sql); j++ {
		c := sql[j]
		if c == '$' {
			return sql[i : j+1], j + 1, true
		}
		if c != '_' && !(c >= 'a' && c <= 'z') && !(c >= 'A' && c <= 'Z') && !(c >= '0' && c <= '9' && j > i+1) {
			return "", 0, false
		}
	}
	return "", 0, false
}
