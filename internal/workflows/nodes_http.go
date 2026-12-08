package workflows

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"otto/internal/core"
	"otto/internal/netguard"
	"otto/internal/orderedjson"
	"otto/internal/transcript"
	"strconv"
	"strings"
	"time"
)

// The source http_request node is deliberately separate from api_run: no saved
// environment, credentials, scripts, history or allow-local API-client policy.
func (s *Service) executeHTTPRequest(ctx context.Context, node Node) (json.RawMessage, []string, error) {
	p := bindingFields(node.Params)
	method, ok := stringSpec(p, "method")
	if !ok {
		method = "GET"
	}
	method = strings.ToUpper(method)
	target, ok := stringSpec(p, "url")
	if !ok {
		return nil, nil, invalid("http node: missing url")
	}
	guard := s.o.HTTPGuard
	if guard == nil {
		guard = &netguard.Guard{}
	}
	if e := guard.CheckURL(ctx, target); e != nil {
		return nil, nil, core.Error{Kind: core.Upstream, Detail: e.Error()}
	}
	var payload []byte
	if raw, ok := p["body"]; ok && string(raw) != "null" {
		v, e := orderedjson.Decode(raw)
		if e != nil {
			return nil, nil, core.Error{Kind: core.Internal, Detail: e.Error()}
		}
		payload, e = orderedjson.Marshal(v)
		if e != nil {
			return nil, nil, core.Error{Kind: core.Internal, Detail: e.Error()}
		}
	}
	makeRequest := func(method string) (*http.Request, error) {
		var body io.Reader
		if payload != nil {
			body = bytes.NewReader(payload)
		}
		return http.NewRequestWithContext(ctx, method, target, body)
	}
	req, e := makeRequest(method)
	if e != nil {
		req, e = makeRequest("GET")
	}
	if e != nil {
		return nil, nil, core.Error{Kind: core.Upstream, Detail: "http: " + e.Error()}
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("User-Agent", "")
	req.Header.Set("Accept", "*/*")
	// The source reqwest dependency disables default features, including gzip and
	// charset. Preserve its raw-body, String::from_utf8_lossy text behavior.
	client := guard.NewClientWithOptions(netguard.ClientOptions{DisableCompression: true})
	client.Timeout = 30 * time.Second
	defer client.CloseIdleConnections()
	resp, e := client.Do(req)
	if e != nil {
		return nil, nil, core.Error{Kind: core.Upstream, Detail: "http: " + e.Error()}
	}
	defer resp.Body.Close()
	// Source response.text has no size cap. Do not silently impose truncation or
	// a new wire limit here; cancellation and the client deadline bound lifetime.
	raw, e := io.ReadAll(resp.Body)
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	if e != nil {
		raw = nil
	} // exact source text().await.unwrap_or_default()
	text := transcript.LossyUTF8(raw)
	body, e := orderedjson.Decode([]byte(text))
	if e != nil {
		body = text
	}
	status := uint16(resp.StatusCode)
	return encodeRaw(struct {
		Status uint16 `json:"status"`
		Body   any    `json:"body"`
	}{status, body}), []string{"HTTP " + strconv.Itoa(int(status))}, nil
}
