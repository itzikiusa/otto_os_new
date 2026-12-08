package sqlutil

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

type TokenKind uint8

const (
	Word TokenKind = iota
	Quoted
	Punctuation
	Whitespace
	LineComment
	BlockComment
)

type Token struct {
	Kind TokenKind
	Text string
}

// Lex supplies lexical tokens for run-result routing and conservative paging.
// It is NOT an AST and must not be used to prove SQL read-only/native privileges.
func Lex(sql string) ([]Token, error) {
	if !utf8.ValidString(sql) {
		return nil, fmt.Errorf("invalid UTF-8 SQL")
	}
	out := []Token{}
	for i := 0; i < len(sql); {
		start := i
		r, n := utf8.DecodeRuneInString(sql[i:])
		if r == utf8.RuneError && n == 1 {
			return nil, fmt.Errorf("invalid UTF-8 SQL")
		}
		switch {
		case unicode.IsSpace(r):
			i += n
			for i < len(sql) {
				r, n = utf8.DecodeRuneInString(sql[i:])
				if !unicode.IsSpace(r) {
					break
				}
				i += n
			}
			out = append(out, Token{Whitespace, sql[start:i]})
		case strings.HasPrefix(sql[i:], "--"):
			for i < len(sql) && sql[i] != '\n' {
				i++
			}
			out = append(out, Token{LineComment, sql[start:i]})
		case strings.HasPrefix(sql[i:], "/*"):
			j := strings.Index(sql[i+2:], "*/")
			if j < 0 {
				return nil, fmt.Errorf("unterminated SQL comment")
			}
			i += j + 4
			out = append(out, Token{BlockComment, sql[start:i]})
		case r == '\'' || r == '"' || r == '`':
			q := byte(r)
			i++
			closed := false
			for i < len(sql) {
				if sql[i] == '\\' && q == '\'' {
					i += 2
					continue
				}
				if sql[i] == q {
					if i+1 < len(sql) && sql[i+1] == q {
						i += 2
						continue
					}
					i++
					closed = true
					break
				}
				_, size := utf8.DecodeRuneInString(sql[i:])
				i += size
			}
			if !closed {
				return nil, fmt.Errorf("unterminated SQL quote")
			}
			out = append(out, Token{Quoted, sql[start:i]})
		case r == '$':
			if tag, after, ok := openDollar(sql, i); ok {
				j := strings.Index(sql[after:], tag)
				if j < 0 {
					return nil, fmt.Errorf("unterminated SQL dollar quote")
				}
				i = after + j + len(tag)
				out = append(out, Token{Quoted, sql[start:i]})
				break
			}
			fallthrough
		case unicode.IsLetter(r) || r == '_' || r == '#':
			i += n
			for i < len(sql) {
				r, n = utf8.DecodeRuneInString(sql[i:])
				if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '$' && r != '#' {
					break
				}
				i += n
			}
			out = append(out, Token{Word, sql[start:i]})
		default:
			i += n
			out = append(out, Token{Punctuation, sql[start:i]})
		}
	}
	return out, nil
}
func StripLeadingComments(sql string) string {
	s := strings.TrimLeftFunc(sql, unicode.IsSpace)
	for {
		if rest, ok := strings.CutPrefix(s, "--"); ok {
			_, s, _ = strings.Cut(rest, "\n")
			s = strings.TrimLeftFunc(s, unicode.IsSpace)
		} else if rest, ok := strings.CutPrefix(s, "/*"); ok {
			_, s, _ = strings.Cut(rest, "*/")
			s = strings.TrimLeftFunc(s, unicode.IsSpace)
		} else {
			return s
		}
	}
}
func FirstKeyword(sql string) string {
	s := StripLeadingComments(sql)
	i := 0
	for i < len(s) && (s[i] >= 'a' && s[i] <= 'z' || s[i] >= 'A' && s[i] <= 'Z') {
		i++
	}
	return strings.ToUpper(s[:i])
}

type RowLimit struct {
	SQL     string
	Limited bool
}

func InjectRowLimit(statement string, limit uint64, offset *uint64) RowLimit {
	unchanged := RowLimit{statement, false}
	trimmed := strings.TrimRightFunc(strings.TrimRight(strings.TrimSpace(statement), ";"), unicode.IsSpace)
	head := StripLeadingComments(strings.ToLower(trimmed))
	first := FirstKeyword(head)
	if first != "SELECT" && first != "WITH" && !strings.HasPrefix(head, "(") {
		return unchanged
	}
	if strings.Contains(trimmed, ";") {
		return unchanged
	}
	tokens, e := Lex(trimmed)
	if e != nil {
		return unchanged
	}
	skip := "|LIMIT|FETCH|OFFSET|FORMAT|SETTINGS|INTO|FOR|UNION|INTERSECT|EXCEPT|LOCK|UPDATE|DELETE|INSERT|MERGE|"
	for _, t := range tokens {
		if t.Kind == Word && (strings.Contains(t.Text, "#") || strings.Contains(skip, "|"+strings.ToUpper(t.Text)+"|")) {
			return unchanged
		}
	}
	sep := " "
	if len(tokens) > 0 && tokens[len(tokens)-1].Kind == LineComment {
		sep = "\n"
	}
	sql := trimmed + sep + "LIMIT " + strconv.FormatUint(limit, 10)
	if offset != nil && *offset > 0 {
		sql += " OFFSET " + strconv.FormatUint(*offset, 10)
	}
	return RowLimit{sql, true}
}

type ReadClass uint8

const (
	Unknown ReadClass = iota
	Read
	ProvableRead
	Write
)

func (c ReadClass) ReturnsRows() bool { return c == Read || c == ProvableRead }

// ReadClassOf selects row-fetch versus execute result shape only. In particular
// PostgreSQL WITH can mutate data and still returns rows; this is NOT permission.
// MySQL WITH needs the caller's actual dialect AST proof, never a prefix guess.
func ReadClassOf(d Dialect, sql string, proveRead func(Dialect, string) bool) ReadClass {
	kw := FirstKeyword(sql)
	reads := ""
	switch d {
	case Mysql:
		reads = "|SELECT|SHOW|DESC|DESCRIBE|EXPLAIN|"
	case Postgres:
		reads = "|SELECT|WITH|SHOW|EXPLAIN|TABLE|VALUES|"
	case Clickhouse:
		reads = "|SELECT|SHOW|DESC|DESCRIBE|EXPLAIN|WITH|EXISTS|CHECK|KILL|BACKUP|RESTORE|"
		tokens, e := Lex(sql)
		if e != nil {
			return Unknown
		}
		kw = ""
		for _, t := range tokens {
			if t.Kind == Whitespace || t.Kind == LineComment || t.Kind == BlockComment || t.Kind == Punctuation && t.Text == "(" {
				continue
			}
			if t.Kind == Word {
				kw = strings.ToUpper(t.Text)
			}
			break
		}
	default:
		return Unknown
	}
	if kw == "" {
		return Unknown
	}
	if strings.Contains(reads, "|"+kw+"|") {
		return Read
	}
	if d == Mysql && kw == "WITH" && proveRead != nil && proveRead(d, sql) {
		return ProvableRead
	}
	return Write
}
func LeavesSessionState(statement string) bool {
	kw := FirstKeyword(statement)
	if strings.Contains("|SET|USE|BEGIN|START|LOCK|UNLOCK|XA|SAVEPOINT|PREPARE|EXECUTE|DEALLOCATE|COMMIT|ROLLBACK|END|HANDLER|DECLARE|CALL|DO|LISTEN|DISCARD|RESET|", "|"+kw+"|") {
		return true
	}
	upper := strings.ToUpper(statement)
	words := strings.FieldsFunc(upper, func(r rune) bool { return !(r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '$') })
	has := func(w string) bool {
		for _, v := range words {
			if v == w {
				return true
			}
		}
		return false
	}
	return (kw == "SELECT" || kw == "WITH" || kw == "TABLE" || kw == "VALUES") && (has("INTO") || strings.Contains(upper, ":=")) || kw == "CREATE" && (has("TEMPORARY") || has("TEMP")) || has("GET_LOCK") || strings.Contains(upper, "ADVISORY_LOCK") || has("SET_CONFIG")
}
