package mcphttp

import (
	"io"
	"otto/internal/httpjson"
	"otto/internal/mcp/outward"
	"otto/internal/orderedjson"
	"otto/internal/telemetryrequest"
	"strings"
)

func rpcResponse(c *call, response outward.RPCResponse) (any, error) {
	if response.Body == nil {
		return emptyStatus(response.Status), nil
	}
	return statusBody{status: response.Status, body: response.Body}, nil
}
func (h *Handler) rpcGet(c *call) (any, error) { return rpcResponse(c, outward.RPCGetResponse()) }
func (h *Handler) rpcPost(c *call) (any, error) {
	// Source Query<HashMap<String,String>> keeps the final duplicate rather than
	// reporting a typed-DTO duplicate-field rejection. Raw Bytes ignores media.
	query := sourceMapQuery(c.r.URL.RawQuery)
	raw, err := io.ReadAll(io.LimitReader(c.r.Body, httpjson.DefaultBodyLimit+1))
	if err != nil {
		httpjson.Text(c.w, 400, "Failed to buffer the request body: "+err.Error())
		return nil, alreadyWritten
	}
	if len(raw) > httpjson.DefaultBodyLimit {
		httpjson.Text(c.w, 413, "Failed to buffer the request body: length limit exceeded")
		return nil, alreadyWritten
	}
	body, err := orderedjson.Decode(raw)
	if err != nil {
		return rpcResponse(c, outward.RPCParseError(err.Error()))
	}
	// Match the source's parsed-body marker before profile resolution: a
	// denied profile or a notification still carries long-poll semantics.
	if jsonRPCCallsLongPoll(body) {
		telemetryrequest.Suppress(c.r.Context())
	}
	var profile *string
	if p, ok := query["profile"]; ok {
		profile = &p
	}
	filter, err := h.resolveProfile(c.r.Context(), profile)
	if err != nil {
		return nil, err
	}
	return rpcResponse(c, outward.RPCPostResponse(c.r.Context(), profiledTools{inner: h.outward.Runtime, filter: filter}, c.a, body, h.outward.Version))
}

// jsonRPCCallsLongPoll mirrors the source JSON Value predicate. Only direct
// messages in a top-level batch participate; nested arrays are not traversed.
func jsonRPCCallsLongPoll(body any) bool {
	calls := func(message any) bool {
		object, ok := message.(*orderedjson.Object)
		if !ok {
			return false
		}
		method, _ := object.Get("method")
		if method != "tools/call" {
			return false
		}
		params, _ := object.Get("params")
		arguments, ok := params.(*orderedjson.Object)
		if !ok {
			return false
		}
		value, _ := arguments.Get("name")
		tool, ok := value.(string)
		return ok && strings.TrimPrefix(tool, "otto.") == "wait_session"
	}
	if batch, ok := body.([]any); ok {
		for _, message := range batch {
			if calls(message) {
				return true
			}
		}
		return false
	}
	return calls(body)
}
