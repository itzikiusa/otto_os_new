package sqlutil

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/itzikiusa/otto-plugin-connectors/internal/sqlast"
	"testing"
)

type tokenParser struct {
	sqlast.Parser
	tokens []sqlast.TokenWithSpan
	err    error
}

func (p tokenParser) Tokenize(_ context.Context, r sqlast.TokenizeRequest) (*sqlast.Tokens, error) {
	if !r.Unescape || r.RetainPartial {
		panic("source tokenizer options changed")
	}
	return &sqlast.Tokens{ParserVersion: sqlast.ParserVersion, Tokens: p.tokens}, p.err
}
func word(s string, quote *string) sqlast.TokenWithSpan {
	return sqlast.TokenWithSpan{Token: sqlast.Token{Kind: "Word", Word: &sqlast.Word{Value: s, QuoteStyle: quote}}}
}
func TestParserPagingUsesQuotedWordsAndTrailingCommentShape(t *testing.T) {
	for _, c := range []struct {
		tokens  []sqlast.TokenWithSpan
		want    string
		limited bool
	}{
		{[]sqlast.TokenWithSpan{word("SELECT", nil), word("LIMIT", nil)}, "SELECT input", false},
		{[]sqlast.TokenWithSpan{word("SELECT", nil), word("limit", stringPtr("`"))}, "SELECT input LIMIT 3", true},
		{[]sqlast.TokenWithSpan{word("SELECT", nil), {Token: sqlast.Token{Kind: "Whitespace", Payload: json.RawMessage(`{"SingleLineComment":{"prefix":"--","comment":"x"}}`)}}}, "SELECT input\nLIMIT 3", true},
	} {
		r, e := InjectRowLimitWithParser(context.Background(), tokenParser{tokens: c.tokens}, "SELECT input", 3, nil)
		if e != nil || r.SQL != c.want || r.Limited != c.limited {
			t.Fatal(r, e)
		}
	}
	if r, e := InjectRowLimitWithParser(context.Background(), tokenParser{err: &sqlast.WorkerError{Kind: "tokenize", Message: "bad quote"}}, "SELECT input", 3, nil); e != nil || r.Limited {
		t.Fatal(r, e)
	}
	if _, e := InjectRowLimitWithParser(context.Background(), nil, "SELECT input", 3, nil); e == nil {
		t.Fatal("missing parser silently fell back")
	}
}
func stringPtr(s string) *string { return &s }
func TestParserCHRoutingUsesCompleteTokenizer(t *testing.T) {
	p := tokenParser{tokens: []sqlast.TokenWithSpan{{Token: sqlast.Token{Kind: "LParen"}}, word("SELECT", nil)}}
	if c, e := ReadClassWithParser(context.Background(), p, Clickhouse, "fixture"); e != nil || !c.ReturnsRows() {
		t.Fatal(c, e)
	}
	if c, e := ReadClassWithParser(context.Background(), tokenParser{err: &sqlast.WorkerError{Kind: "tokenize", Message: "bad quote"}}, Clickhouse, "SELECT '"); e != nil || c != Unknown {
		t.Fatal(c, e)
	}
	failure := errors.New("worker unavailable")
	if _, e := ReadClassWithParser(context.Background(), tokenParser{err: failure}, Clickhouse, "SELECT 1"); !errors.Is(e, failure) {
		t.Fatal(e)
	}
}

func TestParserQuotedLeadingKeywordIsUnknown(t *testing.T) {
	c, e := ReadClassWithParser(context.Background(), tokenParser{tokens: []sqlast.TokenWithSpan{word("SELECT", stringPtr("\""))}}, Clickhouse, "fixture")
	if e != nil || c != Unknown {
		t.Fatal(c, e)
	}
}
