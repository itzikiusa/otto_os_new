package browser

import (
	"fmt"
	urlerrors "github.com/nlnwa/whatwg-url/errors"
	whatwg "github.com/nlnwa/whatwg-url/url"
	"strings"
	"unicode"
)

// ParseURL follows source url::Url scheme policy. WHATWG URL canonicalization
// is shared with the other native URL policies; Rust error variants are mapped
// explicitly rather than exposing this library's implementation diagnostics.
func ParseURL(raw string) (string, error) {
	u, err := whatwg.Parse(raw)
	if err != nil {
		detail := "relative URL without a base"
		switch urlerrors.Type(err) {
		case urlerrors.HostMissing:
			detail = "empty host"
		case urlerrors.PortInvalid, urlerrors.PortOutOfRange:
			detail = "invalid port number"
		case urlerrors.IPv4TooManyParts, urlerrors.IPv4NonNumericPart, urlerrors.IPv4OutOfRangePart:
			detail = "invalid IPv4 address"
		case urlerrors.IPv6Unclosed, urlerrors.IPv6InvalidCompression, urlerrors.IPv6TooManyPieces, urlerrors.IPv6MultipleCompression, urlerrors.IPv6InvalidCodePoint, urlerrors.IPv6TooFewPieces, urlerrors.IPv4InIPv6TooManyPieces, urlerrors.IPv4InIPv6InvalidCodePoint, urlerrors.IPv4InIPv6OutOfRangePart, urlerrors.IPv4InIPv6TooFewParts:
			detail = "invalid IPv6 address"
		case urlerrors.DomainInvalidCodePoint:
			detail = "invalid domain character"
		case urlerrors.DomainToASCII, urlerrors.DomainToUnicode:
			detail = "invalid international domain name"
		}
		return "", fmt.Errorf("bad url '%s': %s", raw, detail)
	}
	canonical := u.Href(false)
	scheme := strings.TrimSuffix(u.Protocol(), ":")
	if scheme == "http" || scheme == "https" || scheme == "about" && canonical == "about:blank" {
		return canonical, nil
	}
	return "", fmt.Errorf("unsupported url scheme '%s:' (http/https only)", scheme)
}
func validLabel(id string) bool {
	for _, r := range id {
		if !(unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.Is(unicode.Other_Alphabetic, r) || r == '-' || r == '/' || r == ':' || r == '_') {
			return false
		}
	}
	return true
}

const invalidLabel = "Window labels must only include alphanumeric characters, `-`, `/`, `:` and `_`."
