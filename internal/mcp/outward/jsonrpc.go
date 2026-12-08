// Package outward holds the source Otto-tool catalog and protocol primitives.
// Protocol dispatch always calls a supplied governed authority; it grants none.
package outward

import (
	"context"
	"otto/internal/auth"
	"otto/internal/mcp/valuejson"
)

type OutwardTools interface {
	List(context.Context, auth.Context) []any
	Call(context.Context, auth.Context, string, any) (any, error)
}

// RPCResponse is a protocol result, leaving HTTP write/auth/body limits to the
// host adapter. Nil Body is the source202 notification response with no body.
type RPCResponse struct {
	Status int
	Body   any
}

func rpcError(id any, code int, message string) map[string]any {
	return map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": message}}
}
func rpcOK(id, result any) map[string]any {
	return map[string]any{"jsonrpc": "2.0", "id": id, "result": result}
}
func RPCGetResponse() RPCResponse {
	return RPCResponse{Status: 405, Body: rpcError(nil, -32000, "this MCP server does not offer a standalone SSE stream; POST JSON-RPC requests instead")}
}
func RPCParseError(detail string) RPCResponse {
	return RPCResponse{Status: 400, Body: rpcError(nil, -32700, "parse error: "+detail)}
}
func NegotiateProtocolVersion(requested string) string {
	switch requested {
	case "2025-06-18", "2025-03-26", "2024-11-05":
		return requested
	default:
		return "2025-03-26"
	}
}
func RPCPostResponse(ctx context.Context, tools OutwardTools, caller auth.Context, body any, serverVersion string) RPCResponse {
	if batch, ok := body.([]any); ok {
		if len(batch) == 0 {
			return RPCResponse{Status: 200, Body: rpcError(nil, -32600, "invalid request: empty batch")}
		}
		out := []any{}
		for _, message := range batch {
			if response := handleOne(ctx, tools, caller, message, serverVersion); response != nil {
				out = append(out, response)
			}
		}
		if len(out) == 0 {
			return RPCResponse{Status: 202}
		}
		return RPCResponse{Status: 200, Body: out}
	}
	if response := handleOne(ctx, tools, caller, body, serverVersion); response != nil {
		return RPCResponse{Status: 200, Body: response}
	}
	return RPCResponse{Status: 202}
}
func handleOne(ctx context.Context, tools OutwardTools, caller auth.Context, message any, version string) any {
	object, ok := objectMap(message)
	if !ok {
		return rpcError(nil, -32600, "invalid request: not a JSON-RPC object")
	}
	id, hasID := object["id"]
	method, hasMethod := object["method"].(string)
	if !hasMethod {
		if hasID {
			return rpcError(id, -32600, "invalid request: missing method")
		}
		return nil
	}
	// Notification-form tool calls are never executed, regardless of method.
	if !hasID {
		return nil
	}
	switch method {
	case "initialize":
		params, _ := objectMap(object["params"])
		requested, _ := params["protocolVersion"].(string)
		return rpcOK(id, map[string]any{"protocolVersion": NegotiateProtocolVersion(requested), "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "otto", "version": version}})
	case "notifications/initialized", "initialized":
		return nil
	case "ping":
		return rpcOK(id, map[string]any{})
	case "tools/list":
		list := tools.List(ctx, caller)
		if list == nil {
			list = []any{}
		}
		return rpcOK(id, map[string]any{"tools": list})
	case "tools/call":
		params, _ := objectMap(object["params"])
		name, ok := params["name"].(string)
		if !ok || name == "" {
			return rpcError(id, -32602, "invalid params: missing tool name")
		}
		args, present := params["arguments"]
		if !present {
			args = map[string]any{}
		}
		envelope, err := tools.Call(ctx, caller, name, args)
		isError := false
		if err != nil {
			envelope = map[string]any{"error": err.Error()}
			isError = true
		} else {
			fields, _ := objectMap(envelope)
			decision, _ := fields["decision"].(string)
			explicit, _ := fields["is_error"].(bool)
			isError = decision == "denied" || decision == "error" || explicit
		}
		return rpcOK(id, toolResult(envelope, isError))
	default:
		return rpcError(id, -32601, "method not found: "+method)
	}
}
func toolResult(value any, isError bool) map[string]any {
	raw, err := valuejson.MarshalIndent(value)
	if err != nil {
		raw, _ = valuejson.Marshal(value)
	}
	return map[string]any{"content": []any{map[string]any{"type": "text", "text": string(raw)}}, "isError": isError}
}
