package browser

import (
	"context"
	"errors"
	"fmt"
	"otto/internal/sqlast"
)

// ParserError is infrastructure, not source-invalid CSS. The wrapping retains
// cancellation/protocol/startup identities and never triggers reader fallback.
type ParserError struct {
	Operation string
	Cause     error
}

func (e *ParserError) Error() string { return e.Operation + " failed: " + e.Cause.Error() }
func (e *ParserError) Unwrap() error { return e.Cause }

// ParserExtractor requires the actual pure upstream HTML dependency worker;
// there is no fallback to the rejected inexact Go HTML/CSS candidate.
type ParserExtractor struct{ parser sqlast.HTMLParser }

func NewParserExtractor(parser sqlast.HTMLParser) (*ParserExtractor, error) {
	if parser == nil {
		return nil, fmt.Errorf("browser: HTML parser is required")
	}
	return &ParserExtractor{parser}, nil
}
func (e *ParserExtractor) Extract(ctx context.Context, url, html string, degraded bool, engine string) (Page, error) {
	if err := ctx.Err(); err != nil {
		return Page{}, err
	}
	v, err := e.parser.ExtractHTML(ctx, html)
	if err != nil {
		return Page{}, &ParserError{"page extraction", err}
	}
	return Page{URL: url, Title: v.Title, HTML: html, Markdown: v.Markdown, Degraded: degraded, Engine: engine}, nil
}
func (e *ParserExtractor) Query(ctx context.Context, html, selector string) ([]MatchedNode, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	values, err := e.parser.SelectHTML(ctx, html, selector)
	if err != nil {
		var syntax *sqlast.HTMLSelectorError
		if errors.As(err, &syntax) {
			return nil, &EngineError{Kind: Navigation, Message: syntax.Message}
		}
		return nil, &ParserError{"selector query", err}
	}
	out := make([]MatchedNode, 0, len(values))
	for _, v := range values {
		out = append(out, MatchedNode{Selector: v.Selector, OuterHTML: v.OuterHTML, Text: v.Text})
	}
	return out, nil
}
func (e *ParserExtractor) CheckSelector(ctx context.Context, selector string) error {
	return e.parser.CheckHTMLSelector(ctx, selector)
}
