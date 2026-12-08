package sqlast

import (
	"bytes"
	"context"
	"encoding/json"
	"unicode/utf8"
)

// HTML syntax uses the same supervised dependency process as SQL/regex, with
// separate result identity and no authorization, URL fetch or host callbacks.
type HTMLExtract struct {
	Title          string `json:"title"`
	Readability    string `json:"readability"`
	Markdown       string `json:"markdown"`
	DirectMarkdown string `json:"direct_markdown"`
}
type HTMLMatch struct {
	Selector  string `json:"selector"`
	OuterHTML string `json:"outer_html"`
	Text      string `json:"text"`
}
type HTMLSelectorError struct{ Message string }

func (e *HTMLSelectorError) Error() string { return e.Message }

// HTMLParser is an independent capability; SQL-only parsers need not implement it.
type HTMLParser interface {
	ExtractHTML(context.Context, string) (HTMLExtract, error)
	SelectHTML(context.Context, string, string) ([]HTMLMatch, error)
	CheckHTMLSelector(context.Context, string) error
	MarkdownHTML(context.Context, string) (string, error)
}

func htmlString(raw json.RawMessage) (string, error) {
	var s string
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) || json.Unmarshal(raw, &s) != nil {
		return "", ErrProtocol
	}
	return s, nil
}
func htmlPayload(raw []byte) (json.RawMessage, error) {
	fields, err := object(raw, "html_parser_version", "html")
	if err != nil || len(fields) != 2 {
		return nil, ErrProtocol
	}
	version, err := object(fields["html_parser_version"], "wrapper", "scraper", "ego_tree", "html5ever")
	if err != nil || len(version) != 4 {
		return nil, ErrProtocol
	}
	if !bytes.Equal(version["wrapper"], []byte("1")) {
		return nil, ErrProtocol
	}
	for key, want := range map[string]string{"scraper": "0.29.0", "ego_tree": "0.11.1", "html5ever": "0.40.1"} {
		v, err := htmlString(version[key])
		if err != nil || v != want {
			return nil, ErrProtocol
		}
	}
	return fields["html"], nil
}
func decodeHTMLExtract(raw []byte) (HTMLExtract, error) {
	payload, err := htmlPayload(raw)
	if err != nil {
		return HTMLExtract{}, err
	}
	fields, err := object(payload, "title", "readability", "markdown", "direct_markdown")
	if err != nil || len(fields) != 4 {
		return HTMLExtract{}, ErrProtocol
	}
	for _, r := range fields {
		if _, err := htmlString(r); err != nil {
			return HTMLExtract{}, err
		}
	}
	var out HTMLExtract
	if json.Unmarshal(payload, &out) != nil {
		return out, ErrProtocol
	}
	return out, nil
}
func htmlSyntax(raw json.RawMessage) (*HTMLSelectorError, error) {
	if bytes.Equal(raw, []byte("null")) {
		return nil, nil
	}
	s, err := htmlString(raw)
	if err != nil || s == "" {
		return nil, ErrProtocol
	}
	return &HTMLSelectorError{s}, nil
}
func decodeHTMLSelect(raw []byte) ([]HTMLMatch, *HTMLSelectorError, error) {
	payload, err := htmlPayload(raw)
	if err != nil {
		return nil, nil, err
	}
	fields, err := object(payload, "matches", "error")
	if err != nil || len(fields) != 2 {
		return nil, nil, ErrProtocol
	}
	syntax, err := htmlSyntax(fields["error"])
	if err != nil {
		return nil, nil, err
	}
	if syntax != nil {
		if !bytes.Equal(fields["matches"], []byte("null")) {
			return nil, nil, ErrProtocol
		}
		return nil, syntax, nil
	}
	var values []json.RawMessage
	if json.Unmarshal(fields["matches"], &values) != nil || values == nil || len(values) > 500 {
		return nil, nil, ErrProtocol
	}
	out := make([]HTMLMatch, 0, len(values))
	for _, raw := range values {
		f, err := object(raw, "selector", "outer_html", "text")
		if err != nil || len(f) != 3 {
			return nil, nil, ErrProtocol
		}
		for _, r := range f {
			if _, err := htmlString(r); err != nil {
				return nil, nil, err
			}
		}
		var v HTMLMatch
		if json.Unmarshal(raw, &v) != nil {
			return nil, nil, ErrProtocol
		}
		out = append(out, v)
	}
	return out, nil, nil
}
func htmlBody(value any) (json.RawMessage, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, ErrProtocol
	}
	return raw, nil
}
func (c *Client) ExtractHTML(ctx context.Context, html string) (HTMLExtract, error) {
	if !utf8.ValidString(html) {
		return HTMLExtract{}, ErrProtocol
	}
	body, err := htmlBody(map[string]string{"html": html})
	if err != nil {
		return HTMLExtract{}, err
	}
	var out HTMLExtract
	_, err = c.call(ctx, map[string]any{"op": "html_extract", "html_body": body}, func(raw json.RawMessage) error { var e error; out, e = decodeHTMLExtract(raw); return e })
	return out, err
}
func (c *Client) SelectHTML(ctx context.Context, html, selector string) ([]HTMLMatch, error) {
	if !utf8.ValidString(html) || !utf8.ValidString(selector) {
		return nil, ErrProtocol
	}
	body, err := htmlBody(map[string]string{"html": html, "selector": selector})
	if err != nil {
		return nil, err
	}
	var out []HTMLMatch
	var syntax *HTMLSelectorError
	_, err = c.call(ctx, map[string]any{"op": "html_select", "html_body": body}, func(raw json.RawMessage) error {
		var e error
		out, syntax, e = decodeHTMLSelect(raw)
		if e == nil {
			for _, m := range out {
				if m.Selector != selector {
					return ErrProtocol
				}
			}
		}
		return e
	})
	if err != nil {
		return nil, err
	}
	if syntax != nil {
		return nil, syntax
	}
	return out, nil
}
func (c *Client) CheckHTMLSelector(ctx context.Context, selector string) error {
	if !utf8.ValidString(selector) {
		return ErrProtocol
	}
	body, err := htmlBody(map[string]string{"selector": selector})
	if err != nil {
		return err
	}
	var syntax *HTMLSelectorError
	_, err = c.call(ctx, map[string]any{"op": "html_check_selector", "html_body": body}, func(raw json.RawMessage) error {
		p, e := htmlPayload(raw)
		if e != nil {
			return e
		}
		f, e := object(p, "error")
		if e != nil || len(f) != 1 {
			return ErrProtocol
		}
		syntax, e = htmlSyntax(f["error"])
		return e
	})
	if err != nil {
		return err
	}
	if syntax != nil {
		return syntax
	}
	return nil
}
func (c *Client) MarkdownHTML(ctx context.Context, html string) (string, error) {
	if !utf8.ValidString(html) {
		return "", ErrProtocol
	}
	body, err := htmlBody(map[string]string{"html": html})
	if err != nil {
		return "", err
	}
	var text string
	_, err = c.call(ctx, map[string]any{"op": "html_markdown", "html_body": body}, func(raw json.RawMessage) error {
		p, e := htmlPayload(raw)
		if e != nil {
			return e
		}
		f, e := object(p, "text")
		if e != nil || len(f) != 1 {
			return ErrProtocol
		}
		text, e = htmlString(f["text"])
		return e
	})
	return text, err
}
