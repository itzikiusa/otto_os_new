package browser

import (
	"context"
	whatwgerrors "github.com/nlnwa/whatwg-url/errors"
	whatwg "github.com/nlnwa/whatwg-url/url"
	"otto/internal/core"
	"otto/internal/rustdebug"
	"otto/internal/sqlast"
	"strings"
	"unicode/utf8"
)

const TabURLMaxChars = 8192
const TabTitleMaxChars = 300
const SelectorMaxChars = 512

func invalid(detail string) error { return core.Error{Kind: core.Invalid, Detail: detail} }
func ValidateTabURL(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return invalid("url is required")
	}
	if utf8.RuneCountInString(raw) > TabURLMaxChars {
		return invalid("url too long (max 8192 chars)")
	}
	if raw == "about:blank" {
		return nil
	}
	u, e := whatwg.Parse(raw)
	if e != nil {
		return sourceURLParseError(e)
	}
	if u.Scheme() != "http" && u.Scheme() != "https" {
		return invalid("unsupported url scheme " + rustdebug.Quote(u.Scheme()) + " (http or https only)")
	}
	return nil
}

// Project typed WHATWG failures onto source url::ParseError Display variants.
// Do not echo a parser's input-bearing diagnostic (it can contain URL secrets).
// URL shape validation does not run net/url's stricter percent-path parser.
func sourceURLParseError(err error) error {
	message := ""
	switch whatwgerrors.Type(err) {
	case whatwgerrors.MissingSchemeNonRelativeURL:
		message = "relative URL without a base"
	case whatwgerrors.HostMissing:
		message = "empty host"
	case whatwgerrors.PortOutOfRange, whatwgerrors.PortInvalid:
		message = "invalid port number"
	case whatwgerrors.DomainToASCII, whatwgerrors.DomainInvalidCodePoint:
		message = "invalid international domain name"
	case whatwgerrors.HostInvalidCodePoint:
		message = "invalid domain character"
	case whatwgerrors.IPv4TooManyParts, whatwgerrors.IPv4NonNumericPart, whatwgerrors.IPv4OutOfRangePart:
		message = "invalid IPv4 address"
	case whatwgerrors.IPv6Unclosed, whatwgerrors.IPv6InvalidCompression, whatwgerrors.IPv6TooManyPieces, whatwgerrors.IPv6MultipleCompression, whatwgerrors.IPv6InvalidCodePoint, whatwgerrors.IPv6TooFewPieces, whatwgerrors.IPv4InIPv6TooManyPieces, whatwgerrors.IPv4InIPv6InvalidCodePoint, whatwgerrors.IPv4InIPv6OutOfRangePart, whatwgerrors.IPv4InIPv6TooFewParts:
		message = "invalid IPv6 address"
	default:
		return core.Error{Kind: core.Internal, Detail: "URL parser error classification unavailable"}
	}
	return invalid("invalid url: " + message)
}
func CleanTitle(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	return takeChars(s, TabTitleMaxChars)
}
func takeChars(s string, n int) string {
	count := 0
	for i := range s {
		if count == n {
			return s[:i]
		}
		count++
	}
	return s
}
func CheckQuerySelector(ctx context.Context, p sqlast.HTMLParser, selector string) error {
	if utf8.RuneCountInString(selector) > SelectorMaxChars {
		return invalid("selector too long (max 512 chars)")
	}
	if strings.TrimSpace(selector) == "" {
		return invalid("selector is required")
	}
	if e := p.CheckHTMLSelector(ctx, selector); e != nil {
		if se, ok := e.(*sqlast.HTMLSelectorError); ok {
			return invalid(se.Message)
		}
		return &ParserError{Operation: "selector validation", Cause: e}
	}
	return nil
}
