package connectioncmd

// State transitions and quoting are adapted from shell-words 1.1.1 by Tomasz
// Miąsko, under the MIT license reproduced in LICENSE-shell-words. Matching
// its small POSIX grammar matters: it is not a shell and performs no expansion.
import (
	"errors"
	"strings"
)

func quoteWord(s string) string {
	if s == "" {
		return "''"
	}
	if !strings.ContainsAny(s, "\n'|&;<>()$`\\\" \t*?[#~=%") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}
func splitWords(s string) ([]string, error) {
	const (
		delimiter = iota
		backslash
		unquoted
		unquotedBackslash
		singleQuoted
		doubleQuoted
		doubleBackslash
		comment
	)
	state := delimiter
	words := make([]string, 0)
	var word strings.Builder
	flush := func() { words = append(words, word.String()); word.Reset() }
	for _, c := range s {
		switch state {
		case delimiter:
			switch c {
			case '\'':
				state = singleQuoted
			case '"':
				state = doubleQuoted
			case '\\':
				state = backslash
			case '\t', ' ', '\n':
			case '#':
				state = comment
			default:
				word.WriteRune(c)
				state = unquoted
			}
		case backslash:
			if c == '\n' {
				state = delimiter
			} else {
				word.WriteRune(c)
				state = unquoted
			}
		case unquoted:
			switch c {
			case '\'':
				state = singleQuoted
			case '"':
				state = doubleQuoted
			case '\\':
				state = unquotedBackslash
			case '\t', ' ', '\n':
				flush()
				state = delimiter
			default:
				word.WriteRune(c)
			}
		case unquotedBackslash:
			if c != '\n' {
				word.WriteRune(c)
			}
			state = unquoted
		case singleQuoted:
			if c == '\'' {
				state = unquoted
			} else {
				word.WriteRune(c)
			}
		case doubleQuoted:
			switch c {
			case '"':
				state = unquoted
			case '\\':
				state = doubleBackslash
			default:
				word.WriteRune(c)
			}
		case doubleBackslash:
			switch c {
			case '\n':
			case '$', '`', '"', '\\':
				word.WriteRune(c)
			default:
				word.WriteRune('\\')
				word.WriteRune(c)
			}
			state = doubleQuoted
		case comment:
			if c == '\n' {
				state = delimiter
			}
		}
	}
	switch state {
	case singleQuoted, doubleQuoted, doubleBackslash:
		return nil, errors.New("missing closing quote")
	case backslash, unquotedBackslash:
		word.WriteRune('\\')
		flush()
	case unquoted:
		flush()
	}
	return words, nil
}
