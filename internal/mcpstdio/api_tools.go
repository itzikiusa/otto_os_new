package mcpstdio

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"otto/internal/mcp/agentrefs"
	"otto/internal/mcp/outward"
	"otto/internal/orderedjson"
)

func toolsAPIBase(h *toolsHTTP) (string, error) {
	if h.creds.workspaceID == nil || *h.creds.workspaceID == "" {
		return "", fmt.Errorf("no workspace context (OTTO_WORKSPACE_ID unset)")
	}
	return "/workspaces/" + outward.Segment(*h.creds.workspaceID) + "/api-client", nil
}
func toolsAPIObjectID(ctx context.Context, h *toolsHTTP, base string, args any, automation, legacy bool) (string, error) {
	arg, kind, label := "request_id", "requests", "request"
	if automation {
		arg, kind, label = "automation_id", "automations", "automation"
	}
	missing := func() error { return fmt.Errorf("pass `%s` (its id or unique name)", arg) }
	reference, err := toolsOptionalString(args, arg)
	if err != nil {
		return "", err
	}
	if reference != nil && strings.TrimSpace(*reference) != "" {
		if agentrefs.LooksLikeID(*reference) {
			return *reference, nil
		}
	} else if legacy {
		reference, err = toolsOptionalString(args, "name")
		if err != nil {
			return "", err
		}
		if reference == nil || *reference == "" {
			return "", missing()
		}
	} else {
		return "", missing()
	}
	overview, err := h.json(ctx, http.MethodGet, base+"/overview?kind="+kind+"&q="+outward.Segment(*reference), nil, toolsCallTimeout)
	if err != nil {
		return "", err
	}
	items, ok := serverValue(overview, kind).([]any)
	if !ok {
		return "", fmt.Errorf("daemon response missing %s array", kind)
	}
	item, err := toolsPickByName(items, *reference, label)
	if err != nil {
		if err.Error() == fmt.Sprintf("no %s named '%s'", label, *reference) {
			return *reference, nil
		}
		return "", err
	}
	id, ok := serverValue(item, "id").(string)
	if !ok {
		return "", fmt.Errorf("matched %s has no id", label)
	}
	return id, nil
}
func toolsRunAPI(ctx context.Context, h *toolsHTTP, name string, args any) (any, *int64, error) {
	switch name {
	case "otto_api_list", "otto_api_get_request", "otto_api_history", "otto_api_execute", "otto_api_upsert_request", "otto_api_run_automation":
	default:
		return nil, nil, fmt.Errorf("unknown tool `%s`", name)
	}
	// Explicit canonical workspace selection retains host authorization.
	if workspace := serverString(args, "workspace_id"); workspace != "" {
		local := *h
		local.creds = h.creds
		local.creds.workspaceID = &workspace
		h = &local
	}
	base, err := toolsAPIBase(h)
	if err != nil {
		return nil, nil, err
	}
	get := func(path string) (any, error) { return h.json(ctx, http.MethodGet, path, nil, toolsCallTimeout) }
	finish := func(value any, err error) (any, *int64, error) {
		if err != nil {
			return nil, nil, err
		}
		out, rows := toolsFinalize(value)
		return out, rows, nil
	}
	e := func(key string, value any) orderedjson.Entry { return orderedjson.Entry{Key: key, Value: value} }
	switch name {
	case "otto_api_list":
		arguments := orderedjson.Clone(args).(*orderedjson.Object)
		arguments.Set("workspace_id", *h.creds.workspaceID)
		return finish(toolsGovernedNativeWrite(ctx, h, "api_list", arguments, toolsCallTimeout))
	case "otto_api_get_request":
		id, err := toolsAPIObjectID(ctx, h, base, args, false, true)
		if err != nil {
			return nil, nil, err
		}
		return finish(toolsGovernedNativeWrite(ctx, h, "api_get_request", serverObject(e("workspace_id", *h.creds.workspaceID), e("request_id", id)), toolsCallTimeout))
	case "otto_api_history":
		id, err := toolsOptionalString(args, "id")
		if err != nil {
			return nil, nil, err
		}
		if id != nil && *id != "" {
			return finish(toolsGovernedNativeWrite(ctx, h, "api_history", serverObject(e("workspace_id", *h.creds.workspaceID), e("id", *id)), toolsCallTimeout))
		}
		limit := uint64(25)
		if _, present := serverField(args, "limit"); present {
			limit, err = toolsArgU64(args, "limit")
			if err != nil {
				return nil, nil, err
			}
			if limit < 1 {
				limit = 1
			}
			if limit > 100 {
				limit = 100
			}
		}
		reference, err := toolsOptionalString(args, "request_id")
		if err != nil {
			return nil, nil, err
		}
		effective := args
		if reference != nil && *reference != "" {
			id, err := toolsAPIObjectID(ctx, h, base, args, false, false)
			if err != nil {
				return nil, nil, err
			}
			object, ok := orderedjson.Clone(args).(*orderedjson.Object)
			if !ok {
				return nil, nil, sourceTaskDrop{}
			}
			object.Set("request_id", id)
			effective = object
		}
		arguments := orderedjson.Clone(effective).(*orderedjson.Object)
		arguments.Set("workspace_id", *h.creds.workspaceID)
		arguments.Set("limit", json.Number(strconv.FormatUint(limit, 10)))
		if _, present := arguments.Get("summary"); !present {
			arguments.Set("summary", true)
		}
		return finish(toolsGovernedNativeWrite(ctx, h, "api_history", arguments, toolsCallTimeout))
	case "otto_api_execute":
		if vars, present := serverField(args, "vars"); present {
			if err := toolsCheckOverrideVars(vars); err != nil {
				return nil, nil, err
			}
		}
		id, err := toolsAPIObjectID(ctx, h, base, args, false, true)
		if err != nil {
			return nil, nil, err
		}
		body := serverObject(e("workspace_id", *h.creds.workspaceID), e("request_id", id))
		environment, err := toolsOptionalString(args, "environment_id")
		if err != nil {
			return nil, nil, err
		}
		if environment == nil || *environment == "" {
			environment, err = toolsOptionalString(args, "environment")
			if err != nil {
				return nil, nil, err
			}
		}
		if environment != nil && *environment != "" {
			raw, err := get(base + "/environments")
			if err != nil {
				return nil, nil, err
			}
			items, ok := raw.([]any)
			if !ok {
				return nil, nil, fmt.Errorf("daemon response missing environments array")
			}
			var found any
			for _, item := range items {
				if text, ok := serverValue(item, "id").(string); ok && text == *environment {
					found = item
					break
				}
			}
			if found == nil {
				overview, err := get(base + "/overview?kind=environments&q=" + outward.Segment(*environment))
				if err != nil {
					return nil, nil, err
				}
				items, ok := serverValue(overview, "environments").([]any)
				if !ok {
					return nil, nil, fmt.Errorf("daemon response missing environments array")
				}
				found, err = toolsPickByName(items, *environment, "environment")
				if err != nil {
					return nil, nil, err
				}
			}
			eid, ok := serverValue(found, "id").(string)
			if !ok {
				return nil, nil, fmt.Errorf("matched environment has no id")
			}
			body.Set("environment_id", eid)
		}
		for _, key := range []string{"vars", "timeout_ms", "confirm", "confirm_new_host", "decode_jwt"} {
			if value, present := serverField(args, key); present {
				body.Set(key, orderedjson.Clone(value))
			}
		}
		ms := uint64(30000)
		if value := outward.U64Lenient(serverValue(args, "timeout_ms")); value != nil {
			ms = *value
		}
		if ms > 60000 {
			ms = 60000
		}
		return finish(toolsGovernedNativeWrite(ctx, h, "api_execute", body, time.Duration(ms)*time.Millisecond+15*time.Second))
	case "otto_api_upsert_request":
		intent, ok := orderedjson.Clone(args).(*orderedjson.Object)
		if !ok {
			return nil, nil, fmt.Errorf("arguments must be an object")
		}
		intent.Set("workspace_id", *h.creds.workspaceID)
		// The digest covers original curl, collection and documentation intent.
		// All preparation and writes execute inside the approved canonical call.
		return finish(toolsGovernedNativeWrite(ctx, h, "api_upsert_request", intent, 30*time.Second))
	case "otto_api_run_automation":
		id, err := toolsAPIObjectID(ctx, h, base, args, true, true)
		if err != nil {
			return nil, nil, err
		}
		return finish(toolsGovernedNativeWrite(ctx, h, "api_run_automation", serverObject(e("workspace_id", *h.creds.workspaceID), e("automation_id", id)), 180*time.Second))
	default:
		return nil, nil, fmt.Errorf("unknown tool `%s`", name)
	}
}
func toolsGovernedNativeWrite(ctx context.Context, h *toolsHTTP, tool string, args any, runBudget time.Duration) (any, error) {
	body := serverObject(orderedjson.Entry{Key: "tool", Value: "otto." + tool}, orderedjson.Entry{Key: "arguments", Value: orderedjson.Clone(args)}, orderedjson.Entry{Key: "wait_seconds", Value: json.Number("15")})
	value, err := h.json(ctx, http.MethodPost, "/mcp/otto-tools/invoke", body, 15*time.Second+runBudget)
	if err != nil {
		return nil, err
	}
	return toolsGovernedNativeResult(tool, value)
}
func toolsGovernedNativeResult(tool string, value any) (any, error) {
	executed, _ := serverValue(value, "executed").(bool)
	isError, _ := serverValue(value, "is_error").(bool)
	if executed && !isError {
		return orderedjson.Clone(serverValue(value, "content")), nil
	}
	switch serverString(value, "decision") {
	case "pending_approval", "dry_run":
		return value, nil
	case "denied":
		reason, ok := serverValue(value, "reason").(string)
		if !ok {
			reason = "refused by policy"
		}
		return nil, fmt.Errorf("%s denied: %s", tool, reason)
	default:
		if message, ok := serverValue(serverValue(value, "content"), "error").(string); ok {
			return nil, fmt.Errorf("%s", message)
		}
		raw, err := orderedjson.Marshal(value)
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("%s failed: %s", tool, raw)
	}
}
