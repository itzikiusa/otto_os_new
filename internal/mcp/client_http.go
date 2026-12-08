//go:build !otto_mcp_provider_disabled

package mcp

import (
	"context"
	"errors"
	"fmt"
	whatwg "github.com/nlnwa/whatwg-url/url"
	"io"
	"net/http"
	"net/url"
	"otto/internal/netguard"
	"strings"
)

func parseClientURL(raw string) (*url.URL, error) {
	parsed, err := whatwg.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid url: %w", err)
	}
	return url.Parse(parsed.Href(false))
}
func sameHTTPOrigin(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	canonicalA, ea := parseClientURL(a.String())
	canonicalB, eb := parseClientURL(b.String())
	if ea != nil || eb != nil {
		return false
	}
	port := func(u *url.URL) string {
		if p := u.Port(); p != "" {
			return p
		}
		switch u.Scheme {
		case "http":
			return "80"
		case "https":
			return "443"
		}
		return ""
	}
	return canonicalA.Scheme == canonicalB.Scheme && strings.EqualFold(canonicalA.Hostname(), canonicalB.Hostname()) && port(canonicalA) == port(canonicalB)
}
func sameOriginRedirects(localOrigin bool) func(*http.Request, []*http.Request) error {
	return func(request *http.Request, previous []*http.Request) error {
		if len(previous) >= 5 {
			return errors.New("too many redirects")
		}
		// Source URL parsing is WHATWG, including special-scheme backslashes.
		if request.Response != nil && request.Response.Request != nil && request.Response.Request.URL != nil {
			if raw := request.Response.Header.Get("Location"); raw != "" {
				parsed, err := whatwg.ParseRef(request.Response.Request.URL.String(), raw)
				if err != nil {
					return http.ErrUseLastResponse
				}
				canonical, err := url.Parse(parsed.Href(false))
				if err != nil {
					return http.ErrUseLastResponse
				}
				old := request.URL.Host
				request.URL = canonical
				if request.Host == "" || request.Host == old {
					request.Host = canonical.Host
				}
			}
		}
		if len(previous) > 0 && sameHTTPOrigin(previous[0].URL, request.URL) && (localOrigin || netguard.CheckURLLiteral(request.URL)) {
			return nil
		}
		return http.ErrUseLastResponse
	}
}

// httpClientFor preserves the owner-authorized explicit local carveout. A
// hostname (except literal localhost) retains full preflight and dial-time DNS
// guarding; an explicit local endpoint bypasses corporate proxy routing.
func httpClientFor(ctx context.Context, raw string, guard *netguard.Guard) (*http.Client, error) {
	parsed, err := parseClientURL(raw)
	if err != nil {
		return nil, err
	}
	if netguard.IsExplicitLocalTarget(parsed) {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.Proxy = nil
		return &http.Client{Transport: &singleDeliveryTransport{base: transport}, Timeout: OperationTimeout, CheckRedirect: sameOriginRedirects(true)}, nil
	}
	if err := guard.CheckURL(ctx, parsed.String()); err != nil {
		return nil, err
	}
	client := guard.NewClient()
	client.Transport = &singleDeliveryTransport{base: client.Transport, fresh: func() http.RoundTripper { return guard.NewClient().Transport }}
	client.Timeout = OperationTimeout
	client.CheckRedirect = sameOriginRedirects(false)
	return client, nil
}

// An application-level failure can carry arbitrary provider text even when
// HTTP succeeded. Only expose JSON-RPC's reserved protocol error codes.
func httpRPCError(failure any) error {
	code, ok := numericID(clientObject(failure)["code"])
	if ok && code >= -32768 && code <= -32000 {
		return fmt.Errorf("MCP HTTP JSON-RPC error (code %d)", code)
	}
	return errors.New("MCP HTTP JSON-RPC error")
}

// parseHTTPMessage consumes at most the source1MiB budget and closes the body
// on every path. SSE replies are delivered as events arrive, before final EOF.
func parseHTTPMessage(response *http.Response, wantID int64, answer func(map[string]any)) (map[string]any, error) {
	defer response.Body.Close()
	contentType := response.Header.Get("Content-Type")
	success := response.StatusCode >= 200 && response.StatusCode < 300
	if success && strings.Contains(contentType, "text/event-stream") {
		parser := sseParser{}
		var fallback map[string]any
		total := 0
		buffer := make([]byte, 8192)
		for {
			n, err := response.Body.Read(buffer)
			total += n
			if total > MaxBodyBytes {
				return nil, errors.New("response exceeded size cap")
			}
			messages := parser.feed(buffer[:n])
			if err == io.EOF {
				messages = append(messages, parser.finish()...)
			}
			for _, message := range messages {
				if reply := serverRequestAnswer(message); reply != nil {
					if answer != nil {
						answer(reply)
					}
					continue
				}
				if !isResponse(message) {
					continue
				}
				obj := clientObject(message)
				if id, ok := numericID(obj["id"]); ok && id == wantID {
					return obj, nil
				}
				if fallback == nil {
					fallback = obj
				}
			}
			if err == io.EOF {
				break
			}
			if err != nil {
				return nil, fmt.Errorf("read body: %w", err)
			}
		}
		if !parser.sawData {
			return nil, errors.New("empty SSE stream")
		}
		if fallback == nil {
			return nil, errors.New("no response for this request in SSE stream")
		}
		return fallback, nil
	}
	if response.ContentLength > MaxBodyBytes {
		return nil, errors.New("response exceeded size cap")
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, MaxBodyBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}
	if len(raw) > MaxBodyBytes {
		return nil, errors.New("response exceeded size cap")
	}
	if !success {
		// A provider error body may echo its configured headers. Keep the
		// HTTP status available without exposing untrusted response bytes.
		return nil, fmt.Errorf("http %d %s", response.StatusCode, http.StatusText(response.StatusCode))
	}
	text := lossyClientUTF8(raw)
	if strings.Contains(contentType, "text/event-stream") {
		return pickSSEResponse(text, wantID)
	}
	value, err := decodeClientJSON([]byte(text))
	if err != nil {
		return nil, fmt.Errorf("parse json: %w", err)
	}
	if batch, ok := value.([]any); ok {
		if result := pickResponse(batch, wantID); result != nil {
			return result, nil
		}
		return nil, errors.New("no response for this request in batch")
	}
	// Source permits any non-batch JSON here; typed handshake/op code decides
	// whether result/error exists. Nil map represents a scalar without fields.
	return clientObject(value), nil
}

// singleDeliveryTransport prevents net/http's implicit POST replay when a
// configured Idempotency-Key header is present. The MCP actor alone decides
// whether delivery was impossible and a fresh retry is safe. Clone only the
// RoundTrip request: http.Client keeps the original GetBody for source-approved
// same-origin307/308 redirects, which are distinct from ambiguous retries.
type singleDeliveryTransport struct {
	base  http.RoundTripper
	fresh func() http.RoundTripper
}

func (t *singleDeliveryTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	clone := request.Clone(request.Context())
	clone.GetBody = nil
	// Real MCP requests always carry a nonempty JSON-RPC body. Keep their
	// source pooled transport. An empty request is otherwise replayable by
	// net/http even without GetBody (including GET or Idempotency-Key POST).
	// Isolate that exceptional case on an equivalent fresh transport instead
	// of faking a body, stripping headers, or changing Content-Length/chunking.
	if clone.Body == nil || clone.Body == http.NoBody {
		var isolated http.RoundTripper
		if t.fresh != nil {
			isolated = t.fresh()
		} else if base, ok := t.base.(*http.Transport); ok {
			isolated = base.Clone()
		}
		if isolated == nil {
			return nil, errors.New("MCP empty request requires an equivalent isolated transport")
		}
		if closer, ok := isolated.(interface{ CloseIdleConnections() }); ok {
			defer closer.CloseIdleConnections()
		}
		return isolated.RoundTrip(clone)
	}
	return t.base.RoundTrip(clone)
}
func (t *singleDeliveryTransport) CloseIdleConnections() {
	if closer, ok := t.base.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}
