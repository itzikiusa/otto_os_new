package selfcall

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"otto/internal/core"
	"otto/internal/mcp/outward"
	"otto/internal/mcp/valuejson"
	"otto/internal/orderedjson"
	"otto/internal/rustutf8"
	"unicode/utf8"
)

const MaxTextChars = 256 * 1024

// RunTool executes the exact source self-call binding over the host-owned client.
// The client owns pooling, proxy/TLS and retry policy; this function does not
// replace it or grant authority. The target endpoint authenticates the token.
func RunTool(ctx context.Context, client *http.Client, base, token, tool string, args any) (any, error) {
	call, err := outward.RouteFor(tool, args)
	if err != nil {
		return nil, err
	}
	text := tool == "k8s_logs" && call.Method == http.MethodGet
	body := call.Body
	if !call.HasBody {
		body = map[string]any{}
	}
	return send(ctx, client, token, base+call.Path, call.Method, body, text)
}
func SelfGet(ctx context.Context, client *http.Client, token, url string) (any, error) {
	return send(ctx, client, token, url, http.MethodGet, nil, false)
}
func SelfPost(ctx context.Context, client *http.Client, token, url string, body any) (any, error) {
	return send(ctx, client, token, url, http.MethodPost, body, false)
}
func SelfPut(ctx context.Context, client *http.Client, token, url string, body any) (any, error) {
	return send(ctx, client, token, url, http.MethodPut, body, false)
}
func SelfPatch(ctx context.Context, client *http.Client, token, url string, body any) (any, error) {
	return send(ctx, client, token, url, http.MethodPatch, body, false)
}
func SelfDelete(ctx context.Context, client *http.Client, token, url string) (any, error) {
	return send(ctx, client, token, url, http.MethodDelete, nil, false)
}
func SelfGetText(ctx context.Context, client *http.Client, token, url string) (any, error) {
	return send(ctx, client, token, url, http.MethodGet, nil, true)
}
func send(ctx context.Context, client *http.Client, token, url, method string, body any, text bool) (any, error) {
	if ctx == nil || client == nil {
		return nil, core.Error{Kind: core.Internal, Detail: "self-call requires context and host HTTP client"}
	}
	var input io.Reader
	hasJSON := method == http.MethodPost || method == http.MethodPut || method == http.MethodPatch
	if hasJSON {
		raw, err := valuejson.Marshal(body)
		if err != nil {
			return nil, core.Error{Kind: core.Upstream, Detail: "self-call: " + err.Error()}
		}
		input = bytes.NewReader(raw)
	}
	request, err := http.NewRequestWithContext(ctx, method, url, input)
	if err != nil {
		return nil, core.Error{Kind: core.Upstream, Detail: "self-call: " + err.Error()}
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("X-Otto-Agent", "mcp-outward")
	if hasJSON {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, core.Error{Kind: core.Upstream, Detail: "self-call: " + err.Error()}
	}
	defer response.Body.Close()
	raw, readErr := io.ReadAll(response.Body)
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		if readErr != nil {
			raw = nil
		}
		return nil, core.Error{Kind: core.Upstream, Detail: outward.SelfCallError(response.StatusCode, rustutf8.Lossy(raw))}
	}
	if readErr != nil {
		return nil, core.Error{Kind: core.Upstream, Detail: outward.SelfCallError(response.StatusCode, "") + "reading the response failed: " + readErr.Error()}
	}
	decoded := rustutf8.Lossy(raw)
	if !text {
		return outward.ParseSelfOK(decoded), nil
	}
	count := utf8.RuneCountInString(decoded)
	truncated := count > MaxTextChars
	if truncated {
		skip := count - MaxTextChars
		seen := 0
		for offset := range decoded {
			if seen == skip {
				decoded = decoded[offset:]
				break
			}
			seen++
		}
	}
	return map[string]any{"text": decoded, "truncated": truncated}, nil
}

func jsonField(value any, key string) any {
	if object, ok := value.(*orderedjson.Object); ok {
		v, _ := object.Get(key)
		return v
	}
	object, _ := value.(map[string]any)
	return object[key]
}
