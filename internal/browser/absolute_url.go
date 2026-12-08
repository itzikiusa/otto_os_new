package browser

import whatwg "github.com/nlnwa/whatwg-url/url"

// ValidateAbsoluteURL is source Url::parse shape validation. Unlike tab
// navigation it imposes no scheme or length policy and performs no DNS lookup.
func ValidateAbsoluteURL(raw string) error {
	_, err := whatwg.Parse(raw)
	if err != nil {
		return sourceURLParseError(err)
	}
	return nil
}
