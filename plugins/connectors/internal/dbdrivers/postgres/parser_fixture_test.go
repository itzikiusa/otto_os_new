package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/sqlutil"
	"github.com/itzikiusa/otto-plugin-connectors/internal/sqlast"
	"strings"
	"testing"
)

// transportParser is deliberately a fixture adapter for native protocol tests;
// it makes no lexical-parity claim. Semantic paging regressions must use actual
// pinned-worker recordings below, including the nested-comment counterexample.
type transportParser struct{ sqlast.Parser }

func (transportParser) Tokenize(_ context.Context, r sqlast.TokenizeRequest) (*sqlast.Tokens, error) {
	if r.Dialect != sqlast.Generic || !r.Unescape || r.RetainPartial {
		return nil, errors.New("unexpected parser mode in native transport fixture")
	}
	if r.SQL == "SELECT id /* outer /* inner */ LIMIT */ FROM t" {
		data, e := os.ReadFile("testdata/nested-comment-oracle.json")
		if e != nil {
			return nil, e
		}
		var record struct {
			Response struct {
				Result sqlast.Tokens `json:"result"`
			} `json:"response"`
		}
		e = json.Unmarshal(data, &record)
		return &record.Response.Result, e
	}
	data, e := os.ReadFile("testdata/paging-source-records.json")
	if e != nil {
		return nil, e
	}
	var recordings struct {
		Cases []struct {
			SQL    string          `json:"sql"`
			Result json.RawMessage `json:"result"`
		}
	}
	if e = json.Unmarshal(data, &recordings); e != nil {
		return nil, e
	}
	for _, record := range recordings.Cases {
		if record.SQL == r.SQL {
			var tokens sqlast.Tokens
			e = json.Unmarshal(record.Result, &tokens)
			return &tokens, e
		}
	}
	tokens, e := sqlutil.Lex(r.SQL)
	if e != nil {
		return &sqlast.Tokens{ParserVersion: sqlast.ParserVersion, LexError: &sqlast.WorkerError{Kind: "tokenize", Message: e.Error()}}, nil
	}
	out := &sqlast.Tokens{ParserVersion: sqlast.ParserVersion}
	for _, t := range tokens {
		tok := sqlast.Token{}
		switch t.Kind {
		case sqlutil.Word:
			tok.Kind = "Word"
			tok.Word = &sqlast.Word{Value: t.Text}
		case sqlutil.LineComment:
			tok.Kind = "Whitespace"
			tok.Payload = json.RawMessage(`{"SingleLineComment":{"prefix":"--","comment":"fixture"}}`)
		case sqlutil.Whitespace, sqlutil.BlockComment:
			tok.Kind = "Whitespace"
		case sqlutil.Quoted:
			tok.Kind = "SingleQuotedString"
			if len(t.Text) >= 2 && (t.Text[0] == '"' || t.Text[0] == '`') {
				q := string(t.Text[0])
				tok.Kind = "Word"
				tok.Word = &sqlast.Word{Value: strings.Trim(t.Text, q), QuoteStyle: &q}
			}
		default:
			tok.Kind = "Period"
		}
		out.Tokens = append(out.Tokens, sqlast.TokenWithSpan{Token: tok})
	}
	return out, nil
}
func newFixtureDriver(t *testing.T) *Driver {
	t.Helper()
	d, e := New(transportParser{})
	if e != nil {
		t.Fatal(e)
	}
	return d
}
