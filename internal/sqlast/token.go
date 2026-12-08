package sqlast

import (
	"bytes"
	"encoding/json"
	"unicode/utf8"
)

type Location struct {
	Line   uint64 `json:"line"`
	Column uint64 `json:"column"`
}
type Span struct {
	Start Location `json:"start"`
	End   Location `json:"end"`
}
type Word struct {
	Value      string  `json:"value"`
	QuoteStyle *string `json:"quote_style"`
	Keyword    string  `json:"keyword"`
}
type Number struct {
	Text string
	Long bool
}
type Token struct {
	Kind    string
	Raw     json.RawMessage
	Payload json.RawMessage
	Word    *Word
	Number  *Number
	Text    *string
}

func (token *Token) UnmarshalJSON(raw []byte) error {
	*token = Token{}
	if !utf8.Valid(raw) {
		return ErrProtocol
	}
	var unit string
	if json.Unmarshal(raw, &unit) == nil {
		if !unitTokenKinds[unit] {
			return ErrProtocol
		}
		token.Kind = unit
		token.Raw = append(json.RawMessage(nil), raw...)
		return nil
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil || len(object) != 1 {
		return ErrProtocol
	}
	for kind, payload := range object {
		if _, err := strictTokenVariant(raw, kind); err != nil {
			return err
		}
		if kind == "" || bytes.Equal(payload, []byte("null")) {
			return ErrProtocol
		}
		token.Kind = kind
		token.Payload = append(json.RawMessage(nil), payload...)
		switch kind {
		case "Word":
			fields, err := strictWord(payload)
			if err != nil {
				return err
			}
			token.Word = fields
		case "Number":
			var tuple []json.RawMessage
			if json.Unmarshal(payload, &tuple) != nil || len(tuple) != 2 {
				return ErrProtocol
			}
			var n Number
			if bytes.Equal(tuple[0], []byte("null")) || bytes.Equal(tuple[1], []byte("null")) || json.Unmarshal(tuple[0], &n.Text) != nil || json.Unmarshal(tuple[1], &n.Long) != nil {
				return ErrProtocol
			}
			token.Number = &n
		case "SingleQuotedString", "DoubleQuotedString", "TripleSingleQuotedString", "TripleDoubleQuotedString", "EscapedStringLiteral", "NationalStringLiteral":
			var text string
			if json.Unmarshal(payload, &text) != nil {
				return ErrProtocol
			}
			token.Text = &text
		}
	}
	token.Raw = append(json.RawMessage(nil), raw...)
	return nil
}
func strictWord(raw []byte) (*Word, error) {
	fields, err := object(raw, "value", "quote_style", "keyword")
	if err != nil || len(fields) != 3 {
		return nil, ErrProtocol
	}
	var word Word
	if json.Unmarshal(raw, &word) != nil || bytes.Equal(fields["value"], []byte("null")) || bytes.Equal(fields["keyword"], []byte("null")) {
		return nil, ErrProtocol
	}
	if word.QuoteStyle != nil && utf8.RuneCountInString(*word.QuoteStyle) != 1 {
		return nil, ErrProtocol
	}
	return &word, nil
}

type TokenWithSpan struct {
	Token   Token  `json:"token"`
	Span    Span   `json:"span"`
	Display string `json:"display"`
}

func DecodeTokenWithSpan(raw []byte) (TokenWithSpan, error) {
	var token TokenWithSpan
	if err := json.Unmarshal(raw, &token); err != nil {
		return token, err
	}
	return token, nil
}
func (token *TokenWithSpan) UnmarshalJSON(raw []byte) error {
	type alias TokenWithSpan
	fields, err := object(raw, "token", "span", "display")
	if err != nil || len(fields) != 3 {
		return ErrProtocol
	}
	for _, value := range fields {
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return ErrProtocol
		}
	}
	var decoded alias
	if json.Unmarshal(raw, &decoded) != nil {
		return ErrProtocol
	}
	*token = TokenWithSpan(decoded)
	return nil
}
func (span *Span) UnmarshalJSON(raw []byte) error {
	type alias Span
	fields, err := object(raw, "start", "end")
	if err != nil || len(fields) != 2 {
		return ErrProtocol
	}
	for _, value := range fields {
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return ErrProtocol
		}
	}
	var decoded alias
	if json.Unmarshal(raw, &decoded) != nil {
		return ErrProtocol
	}
	*span = Span(decoded)
	return nil
}
func (location *Location) UnmarshalJSON(raw []byte) error {
	type alias Location
	fields, err := object(raw, "line", "column")
	if err != nil || len(fields) != 2 {
		return ErrProtocol
	}
	for _, value := range fields {
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return ErrProtocol
		}
	}
	var decoded alias
	if json.Unmarshal(raw, &decoded) != nil {
		return ErrProtocol
	}
	*location = Location(decoded)
	return nil
}
func strictTokenVariant(raw []byte, kind string) (bool, error) {
	fields, err := object(raw, kind)
	if err != nil || len(fields) != 1 {
		return false, ErrProtocol
	}
	payload := fields[kind]
	if bytes.Equal(bytes.TrimSpace(payload), []byte("null")) {
		return false, ErrProtocol
	}
	if stringTokenKinds[kind] {
		var text string
		if json.Unmarshal(payload, &text) != nil {
			return false, ErrProtocol
		}
		return true, nil
	}
	switch kind {
	case "Word", "Number":
		return true, nil
	case "Char":
		var char string
		if json.Unmarshal(payload, &char) != nil || utf8.RuneCountInString(char) != 1 {
			return false, ErrProtocol
		}
		return true, nil
	case "Whitespace":
		var unit string
		if json.Unmarshal(payload, &unit) == nil {
			if unit != "Space" && unit != "Tab" && unit != "Newline" {
				return false, ErrProtocol
			}
			return true, nil
		}
		name, value, err := variant(payload)
		if err != nil {
			return false, err
		}
		switch name {
		case "MultiLineComment":
			var text string
			if json.Unmarshal(value, &text) != nil {
				return false, ErrProtocol
			}
		case "SingleLineComment":
			comment, err := object(value, "prefix", "comment")
			if err != nil || len(comment) != 2 {
				return false, ErrProtocol
			}
			for _, field := range comment {
				var text *string
				if json.Unmarshal(field, &text) != nil || text == nil {
					return false, ErrProtocol
				}
			}
		default:
			return false, ErrProtocol
		}
		return true, nil
	case "DollarQuotedString":
		dollar, err := object(payload, "value", "tag")
		if err != nil || len(dollar) != 2 {
			return false, ErrProtocol
		}
		var value *string
		var tag *string
		if json.Unmarshal(dollar["value"], &value) != nil || value == nil || json.Unmarshal(dollar["tag"], &tag) != nil {
			return false, ErrProtocol
		}
		return true, nil
	case "QuoteDelimitedStringLiteral", "NationalQuoteDelimitedStringLiteral":
		quoted, err := object(payload, "start_quote", "value", "end_quote")
		if err != nil || len(quoted) != 3 {
			return false, ErrProtocol
		}
		for name, field := range quoted {
			var text *string
			if json.Unmarshal(field, &text) != nil || text == nil || name != "value" && utf8.RuneCountInString(*text) != 1 {
				return false, ErrProtocol
			}
		}
		return true, nil
	}
	return false, ErrProtocol
}

type Tokens struct {
	ParserVersion string          `json:"parser_version"`
	Tokens        []TokenWithSpan `json:"tokens"`
	LexError      *WorkerError    `json:"lex_error"`
}

func (tokens *Tokens) UnmarshalJSON(raw []byte) error {
	type alias Tokens
	fields, err := object(raw, "parser_version", "tokens", "lex_error")
	if err != nil || len(fields) != 3 || bytes.Equal(bytes.TrimSpace(fields["tokens"]), []byte("null")) {
		return ErrProtocol
	}
	var decoded alias
	if json.Unmarshal(raw, &decoded) != nil {
		return ErrProtocol
	}
	if !bytes.Equal(bytes.TrimSpace(fields["lex_error"]), []byte("null")) {
		failure, err := decodeWorkerError(fields["lex_error"])
		if err != nil || failure.Kind != "tokenize" {
			return ErrProtocol
		}
		decoded.LexError = failure
	}
	*tokens = Tokens(decoded)
	return nil
}
