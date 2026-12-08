package apiclient

import (
	"context"
	"fmt"
	"golang.org/x/net/http/httpguts"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"net/http"
	"otto/internal/netguard"
	"strings"
)

// buildRequest is shared by one-shot and source long-lived transports. It
// performs no send and installs no whole-body timer.
func buildRequest(ctx context.Context, in ExecuteRequest, vars map[string]any, target string) (*http.Request, error) {
	method := cases.Upper(language.Und).String(in.Method)
	if !httpguts.ValidHeaderFieldName(method) {
		return nil, fmt.Errorf("invalid HTTP method '%s'", in.Method)
	}
	body, contentType, err := prepareBody(in, vars)
	if err != nil {
		return nil, err
	}
	canonical, err := netguard.ParseURL(target)
	if err != nil {
		return nil, err
	}
	q, err := http.NewRequestWithContext(ctx, method, canonical.String(), strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	for _, h := range EnabledKV(in.Headers) {
		name, value := Substitute(h[0], vars), Substitute(h[1], vars)
		if strings.TrimSpace(name) != "" {
			if !httpguts.ValidHeaderFieldName(name) {
				return nil, fmt.Errorf("invalid header name '%s'", name)
			}
			if !httpguts.ValidHeaderFieldValue(value) {
				return nil, fmt.Errorf("invalid header value for '%s'", name)
			}
			q.Header.Add(name, value)
		}
	}
	if in.BodyMode == "multipart" {
		q.Header.Del("Content-Type")
	}
	if _, present := q.Header["Content-Type"]; contentType != "" && !present {
		q.Header.Set("Content-Type", contentType)
	}
	query := [][2]string{}
	for _, p := range EnabledKV(in.Query) {
		query = append(query, [2]string{Substitute(p[0], vars), Substitute(p[1], vars)})
	}
	if err = applyAuth(q, in.Auth, vars, &query); err != nil {
		return nil, err
	}
	if encoded := encodePairs(query); encoded != "" {
		if q.URL.RawQuery != "" {
			q.URL.RawQuery += "&"
		}
		q.URL.RawQuery += encoded
	}
	return q, nil
}
