package sqlast

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"unicode/utf8"
)

const RegexVersion = "1.13.1"
const MaxRegexPatternBytes = 1000
const MaxRegexHaystackBytes = 1 << 20

// RegexMatcher is independent of Parser, so SQL-only consumers need not provide
// a regex implementation. Both interfaces may use the same supervised Client.
type RegexMatcher interface {
	IsMatch(context.Context, string, string) (bool, error)
}

// RegexError is a source assertion failure. Infrastructure errors retain their
// distinct context/protocol/worker identities and must never imply a match.
type RegexError struct{ Message string }

func (e *RegexError) Error() string { return e.Message }
func decodeRegexResult(raw []byte) (bool, *RegexError, error) {
	fields, e := object(raw, "regex_version", "matched", "error")
	if e != nil || len(fields) != 3 {
		return false, nil, ErrProtocol
	}
	var version string
	if json.Unmarshal(fields["regex_version"], &version) != nil || version != RegexVersion {
		return false, nil, ErrProtocol
	}
	matchedNull := bytes.Equal(bytes.TrimSpace(fields["matched"]), []byte("null"))
	errorNull := bytes.Equal(bytes.TrimSpace(fields["error"]), []byte("null"))
	if matchedNull == errorNull {
		return false, nil, ErrProtocol
	}
	if errorNull {
		var matched bool
		if json.Unmarshal(fields["matched"], &matched) != nil {
			return false, nil, ErrProtocol
		}
		return matched, nil, nil
	}
	var message string
	if json.Unmarshal(fields["error"], &message) != nil {
		return false, nil, ErrProtocol
	}
	switch message {
	case "invalid regular expression", "pattern is longer than 1000 characters":
		return false, &RegexError{message}, nil
	default:
		return false, nil, ErrProtocol
	}
}
func (client *Client) IsMatch(ctx context.Context, pattern, haystack string) (bool, error) {
	if !utf8.ValidString(pattern) || !utf8.ValidString(haystack) {
		return false, ErrProtocol
	}
	if len(pattern) > MaxRegexPatternBytes {
		return false, &RegexError{"pattern is longer than 1000 characters"}
	}
	cut := min(len(haystack), MaxRegexHaystackBytes)
	for cut > 0 && cut < len(haystack) && !utf8.RuneStart(haystack[cut]) {
		cut--
	}
	prefix := haystack[:cut]
	if cut < len(haystack) {
		prefix = strings.Clone(prefix)
	}
	var matched bool
	var sourceError *RegexError
	_, e := client.call(ctx, map[string]any{"op": "regex_is_match", "pattern": pattern, "haystack": prefix}, func(raw json.RawMessage) error {
		var e error
		matched, sourceError, e = decodeRegexResult(raw)
		return e
	})
	if e != nil {
		return false, e
	}
	if sourceError != nil {
		return false, sourceError
	}
	return matched, nil
}
