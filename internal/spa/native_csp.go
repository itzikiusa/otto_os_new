package spa

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"

	whatwg "github.com/nlnwa/whatwg-url/url"
)

// NativeCSP is for a document served from the desktop's own asset origin. The
// endpoint is supplied by the native composition root, never a page argument.
// Keep the source's non-daemon allowances; replace historical daemon ports
// with the exact configured HTTP(S) origin and its corresponding WS(S) origin.
func NativeCSP(apiOrigin string) (string, error) {
	origin, err := nativeAPIOrigin(apiOrigin)
	if err != nil {
		return "", err
	}
	ws := "ws" + strings.TrimPrefix(origin, "http")
	parts := strings.Split(CSP, "; ")
	for i, part := range parts {
		switch {
		case strings.HasPrefix(part, "connect-src "):
			parts[i] = "connect-src 'self' " + origin + " " + ws + " blob: data:"
		case strings.HasPrefix(part, "img-src "):
			parts[i] = "img-src 'self' data: blob: https: " + origin
		}
	}
	return strings.Join(parts, "; "), nil
}

// NewNative retains New's asset routing, bytes, caching and error responses.
// Only native asset responses receive the endpoint-specific policy. New remains
// the source-equivalent HTTP server and never acquires a native origin grant.
func NewNative(assets AssetLoader, apiOrigin string) (http.Handler, error) {
	policy, err := NativeCSP(apiOrigin)
	if err != nil {
		return nil, err
	}
	return &handler{assets: assets, csp: policy}, nil
}

// NewNativeWithFirstPartyPlugins composes the native desktop SPA handler with
// verified installed first-party plugin UI serving and import-map injection.
func NewNativeWithFirstPartyPlugins(assets AssetLoader, apiOrigin string, pluginDir string) (http.Handler, error) {
	policy, err := NativeCSP(apiOrigin)
	if err != nil {
		return nil, err
	}
	return &handler{assets: assets, csp: policy, firstParty: NewFirstPartyPluginUI(pluginDir)}, nil
}

func nativeAPIOrigin(raw string) (string, error) {
	invalid := func() (string, error) {
		return "", fmt.Errorf("native API origin must be an HTTP(S) origin without credentials, path, query or fragment")
	}
	// Reject origin decorations before WHATWG canonicalization can erase them.
	// In particular, an empty '?' or '#' is still not a serialized origin.
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" || u.Hostname() == "" || u.User != nil || u.Opaque != "" || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(raw, "#") || strings.HasSuffix(u.Host, ":") {
		return invalid()
	}
	canonical, err := whatwg.Parse(raw)
	if err != nil {
		return invalid()
	}
	// CSP host-source tokens have their own grammar. Do not splice a URL hostname
	// containing wildcard/directive delimiters into the policy. WHATWG also
	// supplies browser-equivalent IPv4, IPv6, IDNA and default-port spelling.
	host := canonical.Host()
	if host == "" {
		return invalid()
	}
	for _, r := range host {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune(".-_:[]", r)) {
			return invalid()
		}
	}
	return canonical.Protocol() + "//" + host, nil
}
