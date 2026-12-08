package mcpstdio

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"otto/internal/orderedjson"
)

func (c *toolsContext) handle(ctx context.Context, message any, version string) (any, error) {
	id, present := serverField(message, "id")
	if !present {
		return nil, nil
	}
	method := serverString(message, "method")
	switch method {
	case "initialize":
		return serverRPCOK(id, serverObject(orderedjson.Entry{Key: "protocolVersion", Value: serverProtocolVersion}, orderedjson.Entry{Key: "capabilities", Value: serverObject(orderedjson.Entry{Key: "tools", Value: serverObject(orderedjson.Entry{Key: "listChanged", Value: true})})}, orderedjson.Entry{Key: "serverInfo", Value: serverObject(orderedjson.Entry{Key: "name", Value: "otto"}, orderedjson.Entry{Key: "version", Value: version})})), nil
	case "initialized", "notifications/initialized":
		return nil, nil
	case "ping":
		return serverRPCOK(id, orderedjson.New()), nil
	case "tools/list":
		tools, err := c.listTools(ctx)
		if err != nil {
			return nil, err
		}
		return serverRPCOK(id, serverObject(orderedjson.Entry{Key: "tools", Value: tools})), nil
	case "tools/call":
		params := serverValue(message, "params")
		name := serverString(params, "name")
		args, present := serverField(params, "arguments")
		if !present {
			args = orderedjson.New()
		}
		result, err := c.toolsCall(ctx, name, args)
		if err != nil {
			return nil, err
		}
		return serverRPCOK(id, result), nil
	default:
		return serverRPCError(id, -32601, "method not found: "+method), nil
	}
}
func (c *toolsContext) toolsCall(ctx context.Context, name string, args any) (any, error) {
	reviewer := c.http.creds.source != nil && *c.http.creds.source == "vault-docs-review"
	if c.http.creds.profiles != nil && !reviewer {
		enabled := c.enabledInfo(ctx, false)
		var refusal string
		switch {
		case enabled == nil || enabled.filter == nil:
			refusal = "cannot verify MCP profile restriction for this session"
		case !enabled.filter.Allows(name):
			refusal = enabled.filter.Denial(name)
		}
		if refusal != "" {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			c.audit(name, args, false, nil)
			return serverToolResult(serverObject(orderedjson.Entry{Key: "error", Value: refusal}), true), nil
		}
	}
	if reviewer {
		apiMutation := name == "otto_api_execute" || name == "otto_api_upsert_request" || name == "otto_api_run_automation"
		vaultMutation := name == "otto_vault_write" || name == "otto_vault_write_file" || name == "otto_vault_rename" || name == "otto_vault_delete"
		if apiMutation || vaultMutation {
			family := "vault mutation"
			if apiMutation {
				family = "API mutation"
			}
			return serverToolResult(toolsErrorValue(fmt.Errorf("%s tools are disabled for documentation review sessions", family)), true), nil
		}
		value, err := c.reviewerRead(ctx, name, args)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		c.audit(name, args, err == nil, nil)
		if err != nil {
			return serverToolResult(toolsErrorValue(err), true), nil
		}
		return serverToolResult(value, false), nil
	}
	var value any
	var failed bool
	var err error
	switch {
	case strings.HasPrefix(name, "mcp__"):
		value, failed, err = c.gatewayCall(ctx, name, args)
	case name == toolsUIRequestControl:
		value, failed, err = c.uiRequestControl(ctx)
	default:
		spec, specErr := toolsGovernedSpec(name)
		if specErr != nil {
			return nil, specErr
		}
		native, nativeErr := toolsNativeName(name)
		if nativeErr != nil {
			return nil, nativeErr
		}
		if spec != nil && !native {
			value, failed, err = c.governedCall(ctx, name, args)
		} else {
			var rows *int64
			value, rows, err = toolsDispatchNative(ctx, c.http, name, args)
			if isSourceTaskDrop(err) {
				return nil, err
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			c.audit(name, args, err == nil, rows)
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return serverToolResult(toolsErrorValue(err), true), nil
	}
	return serverToolResult(value, failed), nil
}
func (c *toolsContext) reviewerRead(ctx context.Context, name string, args any) (any, error) {
	if c.http.creds.workspaceID == nil {
		return nil, fmt.Errorf("no workspace context (OTTO_WORKSPACE_ID unset)")
	}
	if !toolsReviewerRead(name) {
		return nil, fmt.Errorf("tool `%s` is outside the documentation reviewer scope", name)
	}
	arguments, ok := orderedjson.Clone(args).(*orderedjson.Object)
	if !ok {
		arguments = orderedjson.New()
	}
	arguments.Set("workspace_id", *c.http.creds.workspaceID)
	body := serverObject(orderedjson.Entry{Key: "tool", Value: "otto." + strings.TrimPrefix(name, "otto_")}, orderedjson.Entry{Key: "arguments", Value: arguments})
	envelope, err := c.http.json(ctx, http.MethodPost, "/mcp/otto-tools/invoke", body, toolsCallTimeout)
	if err != nil {
		return nil, err
	}
	executed, _ := serverValue(envelope, "executed").(bool)
	if serverString(envelope, "decision") != "allowed" || !executed {
		reason, ok := serverValue(envelope, "reason").(string)
		if !ok {
			reason = "governed reviewer read was denied"
		}
		return nil, fmt.Errorf("%s", reason)
	}
	return orderedjson.Clone(serverValue(envelope, "content")), nil
}
func (c *toolsContext) uiRequestControl(ctx context.Context) (any, bool, error) {
	value, failed, err := c.governedCall(ctx, "otto_ui_state", orderedjson.New())
	if err != nil {
		return nil, false, err
	}
	granted, ok := serverValue(value, "ui_granted").(bool)
	if !ok {
		if info := c.enabledInfo(ctx, false); info != nil {
			granted = info.uiGranted
		}
	}
	note := "UI control is not allowed (yet): the person has to click Allow in Otto. Ask again later only if the task still needs the Otto UI."
	if granted {
		note = "UI control is allowed for this session: the otto_ui_* tools are now in your tool list (re-list tools if your client did not refresh)."
	}
	return serverObject(orderedjson.Entry{Key: "ui_control_granted", Value: granted}, orderedjson.Entry{Key: "note", Value: note}, orderedjson.Entry{Key: "result", Value: value}), failed && !granted, nil
}
