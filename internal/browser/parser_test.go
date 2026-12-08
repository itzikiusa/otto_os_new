package browser

import (
	"context"
	"errors"
	"otto/internal/sqlast"
	"testing"
)

type parserFixture struct{ err error }

func (p parserFixture) ExtractHTML(context.Context, string) (sqlast.HTMLExtract, error) {
	return sqlast.HTMLExtract{Title: "T", Readability: "<p>x</p>", Markdown: "x", DirectMarkdown: "x"}, p.err
}
func (p parserFixture) SelectHTML(context.Context, string, string) ([]sqlast.HTMLMatch, error) {
	if p.err != nil {
		return nil, p.err
	}
	return []sqlast.HTMLMatch{{Selector: "p", OuterHTML: "<p>x</p>", Text: "x"}}, nil
}
func (p parserFixture) CheckHTMLSelector(context.Context, string) error      { return p.err }
func (p parserFixture) MarkdownHTML(context.Context, string) (string, error) { return "x", p.err }
func TestParserAdapterRequiredIdentityAndNoFallback(t *testing.T) {
	if _, err := NewParserExtractor(nil); err == nil {
		t.Fatal("missing parser accepted")
	}
	e, err := NewParserExtractor(parserFixture{})
	if err != nil {
		t.Fatal(err)
	}
	p, err := e.Extract(context.Background(), "https://example.com", "<p>x</p>", true, "fallback")
	if err != nil || p.Title != "T" || p.HTML != "<p>x</p>" || p.Markdown != "x" || p.URL != "https://example.com" || !p.Degraded || p.Engine != "fallback" {
		t.Fatal(p, err)
	}
	m, err := e.Query(context.Background(), "<p>x</p>", "p")
	if err != nil || len(m) != 1 || m[0].OuterHTML != "<p>x</p>" {
		t.Fatal(m, err)
	}
	e, _ = NewParserExtractor(parserFixture{err: &sqlast.HTMLSelectorError{Message: `bad selector "[": EndOfLine`}})
	_, err = e.Query(context.Background(), "x", "[")
	if err == nil || err.Error() != `navigation failed: bad selector "[": EndOfLine` {
		t.Fatal(err)
	}
	e, _ = NewParserExtractor(parserFixture{err: sqlast.ErrProtocol})
	_, err = e.Extract(context.Background(), "u", "x", true, "fallback")
	var pe *ParserError
	if !errors.As(err, &pe) || !errors.Is(err, sqlast.ErrProtocol) {
		t.Fatal("infra error lost", err)
	}
	e, _ = NewParserExtractor(parserFixture{err: context.Canceled})
	_, err = e.Query(context.Background(), "x", "p")
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
