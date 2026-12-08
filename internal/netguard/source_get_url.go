package netguard

import (
	"context"
	"fmt"
	whatwg "github.com/nlnwa/whatwg-url/url"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"
)

// sourceAuthority projects only an already WHATWG-parsed authority into Go.
// Paths, queries and fragments cannot change host classification or a dial.
func sourceAuthority(raw string) (*url.URL, error) {
	parsed, e := whatwg.Parse(raw)
	if e != nil {
		return nil, urlParseFailure(e)
	}
	return &url.URL{Scheme: parsed.Scheme(), Host: parsed.Host()}, nil
}
func CheckSourceURLLiteral(raw string) bool {
	authority, e := sourceAuthority(raw)
	return e == nil && CheckURLLiteral(authority)
}

type sourceGETKey struct{}
type sourceGETRecord struct {
	href, path, query, absolute string
	forceQuery, raw             bool
	logical                     url.URL
}

func sourcePercentDecode(raw string) string {
	var b strings.Builder
	for i := 0; i < len(raw); i++ {
		if raw[i] == '%' && i+2 < len(raw) {
			hex := func(v byte) (byte, bool) {
				switch {
				case v >= '0' && v <= '9':
					return v - '0', true
				case v >= 'a' && v <= 'f':
					return v - 'a' + 10, true
				case v >= 'A' && v <= 'F':
					return v - 'A' + 10, true
				}
				return 0, false
			}
			a, ok := hex(raw[i+1])
			c, ok2 := hex(raw[i+2])
			if ok && ok2 {
				b.WriteByte(a<<4 | c)
				i += 2
				continue
			}
		}
		b.WriteByte(raw[i])
	}
	return b.String()
}
func NewSourceGETRequest(ctx context.Context, raw string) (*http.Request, error) {
	return newSourceGETRequest(ctx, raw, true)
}
func newSourceGETRequest(ctx context.Context, raw string, extractAuth bool) (*http.Request, error) {
	parsed, e := whatwg.Parse(raw)
	if e != nil {
		return nil, urlParseFailure(e)
	}
	if parsed.Scheme() != "http" && parsed.Scheme() != "https" {
		return nil, fmt.Errorf("URL scheme is not allowed")
	}
	if parsed.Host() == "" {
		return nil, fmt.Errorf("url has no host")
	}
	username, password := sourcePercentDecode(parsed.Username()), sourcePercentDecode(parsed.Password())
	auth := false
	// RequestBuilder extracts authority once. Redirect construction deliberately
	// does not mint Basic credentials from an untrusted Location.
	if extractAuth && utf8.ValidString(username) {
		if !utf8.ValidString(password) {
			password = ""
		}
		if username != "" || password != "" {
			auth = true
			parsed.SetUsername("")
			parsed.SetPassword("")
		}
	}
	href := parsed.Href(false)
	withoutFragment, fragment, hasFragment := strings.Cut(href, "#")
	_, query, hasQuery := strings.Cut(withoutFragment, "?")
	path := parsed.Pathname()
	if path == "" {
		path = "/"
	}
	logical := url.URL{Scheme: parsed.Scheme(), Host: parsed.Host(), Path: sourcePercentDecode(path), RawPath: path, RawQuery: query, ForceQuery: hasQuery && query == ""}
	if hasFragment {
		logical.Fragment = sourcePercentDecode(fragment)
		logical.RawFragment = fragment
	}
	record := &sourceGETRecord{href: href, path: path, query: query, forceQuery: logical.ForceQuery, absolute: withoutFragment, logical: logical}
	record.raw = logical.EscapedPath() != path || parsed.Username() != "" || parsed.Password() != ""
	request := (&http.Request{Method: http.MethodGet, URL: &logical, Header: http.Header{"Accept": []string{"*/*"}}, Host: logical.Host, Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1}).WithContext(context.WithValue(ctx, sourceGETKey{}, record))
	if auth {
		request.SetBasicAuth(username, password)
	}
	return request, nil
}
func sourceGETRecordFor(request *http.Request) (*sourceGETRecord, error) {
	if request == nil || request.URL == nil {
		return nil, fmt.Errorf("source GET requires a request URL")
	}
	record, ok := request.Context().Value(sourceGETKey{}).(*sourceGETRecord)
	if !ok {
		return nil, nil
	}
	if request.Method != http.MethodGet || *request.URL != record.logical || (request.Body != nil && request.Body != http.NoBody) {
		return nil, fmt.Errorf("source GET request changed after construction")
	}
	return record, nil
}
func SourceGETURL(request *http.Request) (string, error) {
	record, e := sourceGETRecordFor(request)
	if e != nil {
		return "", e
	}
	if record == nil {
		return "", fmt.Errorf("request was not built by source GET constructor")
	}
	return record.href, nil
}
func ResolveSourceGETReference(previous *http.Request, location string) (string, error) {
	href, e := SourceGETURL(previous)
	if e != nil {
		return "", e
	}
	next, e := whatwg.ParseRef(href, location)
	if e != nil {
		return "", urlParseFailure(e)
	}
	return next.Href(false), nil
}
func SourceGETRedirect(previous *http.Request, resolved string) (*http.Request, error) {
	next, e := newSourceGETRequest(previous.Context(), resolved, false)
	if e != nil {
		return nil, e
	}
	next.Header = previous.Header.Clone()
	before, _ := sourceGETRecordFor(previous)
	after, _ := sourceGETRecordFor(next)
	if before.logical.Scheme != after.logical.Scheme || before.logical.Host != after.logical.Host {
		for _, name := range []string{"Authorization", "Cookie", "Cookie2", "Proxy-Authorization", "Www-Authenticate"} {
			next.Header.Del(name)
		}
	}
	next.Header.Del("Referer")
	if !(before.logical.Scheme == "https" && after.logical.Scheme == "http") {
		referer, e := whatwg.Parse(before.href)
		if e == nil {
			referer.SetUsername("")
			referer.SetPassword("")
			referer.SetHash("")
			next.Header.Set("Referer", referer.Href(false))
		}
	}
	return next, nil
}
