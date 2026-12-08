package mcphttp

import (
	"encoding/json"
	"otto/internal/httpjson"
	"otto/internal/mcp"
	"otto/internal/mcp/caller"
	"otto/internal/mcprepo"
	"otto/internal/orderedjson"
	"otto/internal/redact"
	"strings"
)

var toolCallSchema = httpjson.Schema{Name: "ToolCallAuditReq", Fields: []httpjson.Field{{Name: "tool", Kind: httpjson.String, Required: true}, {Name: "arguments", Kind: httpjson.Value, Default: true}, {Name: "ok", Kind: httpjson.Bool, Required: true}, {Name: "rows", Kind: httpjson.Int64, Nullable: true, Default: true}}}

func (h *Handler) recordToolCall(c *call) (any, error) {
	var req struct {
		Tool      string          `json:"tool"`
		Arguments json.RawMessage `json:"arguments"`
		OK        bool            `json:"ok"`
		Rows      *int64          `json:"rows"`
	}
	if err := decode(c, toolCallSchema, &req); err != nil {
		return nil, err
	}
	sid := caller.CallingSession(c.a)
	if sid == nil {
		return nil, forbidden("only an agent session's credential records its tool calls")
	}
	tool := strings.TrimSpace(req.Tool)
	if tool == "" || len(tool) > 200 {
		return nil, invalid("tool must be 1–200 characters")
	}
	var ws *string
	if s, err := h.outward.Sessions.Get(c.r.Context(), *sid); err == nil {
		ws = &s.WorkspaceID
	}
	var args any
	if len(req.Arguments) > 0 {
		var err error
		args, err = orderedjson.Decode(req.Arguments)
		if err != nil {
			return nil, err
		}
	}
	raw, err := orderedjson.Marshal(redact.RedactJSON(args).Value)
	if err != nil {
		return nil, err
	}
	if err := mcprepo.NewAudit(h.options.Store).Record(c.r.Context(), mcp.NewToolCall{WorkspaceID: ws, SessionID: sid, Tool: tool, ArgsJSON: string(raw), OK: req.OK, Rows: req.Rows}); err != nil {
		return nil, err
	}
	return emptyStatus(204), nil
}
