package mcpstdio

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"otto/internal/mcp/outward"
	"otto/internal/orderedjson"
)

// The normal session dispatcher routes every mapped native capability through
// the authority. Low-level endpoint adapters remain independently testable.
func toolsDispatchNative(ctx context.Context, h *toolsHTTP, name string, args any) (any, *int64, error) {
	spec, err := toolsNativeGovernedSpec(name)
	if err != nil {
		return nil, nil, err
	}
	if spec == nil || strings.HasPrefix(name, "otto_api_") {
		return toolsRunNative(ctx, h, name, args)
	}
	if repo, err := toolsMetadataContains("repo_tools", name); err != nil {
		return nil, nil, err
	} else if repo {
		args, err = toolsResolveRepoArg(ctx, h, args)
		if err != nil {
			return nil, nil, err
		}
	}
	resolved, err := toolsResolveNativeRefs(ctx, h, name, args)
	if err != nil {
		return nil, nil, err
	}
	if resolved != nil {
		args = resolved
	}
	return toolsRunMappedNative(ctx, h, name, args, spec)
}

// The policy executes the target, rather than returning a permit for a later
// ungoverned write. Native adapters only prepare arguments and shape its result.
func toolsRunMappedNative(ctx context.Context, h *toolsHTTP, name string, args any, spec map[string]any) (any, *int64, error) {
	full, _ := spec["name"].(string)
	short := strings.TrimPrefix(full, "otto.")
	arguments, ok := orderedjson.Clone(args).(*orderedjson.Object)
	if !ok {
		arguments = orderedjson.New()
	}
	workspace := h.creds.workspaceID
	if selected := serverString(arguments, "workspace_id"); selected != "" {
		workspace = &selected
	}
	twin, err := toolsTwinRoute(name, args, workspace, h.creds.sessionID)
	if err != nil {
		return nil, nil, err
	}
	if twin != nil {
		arguments = twin.arguments.(*orderedjson.Object)
	}
	// Legacy assistant routes always attribute to the actual calling session.
	if strings.HasPrefix(name, "assistant_") && h.creds.sessionID != nil {
		arguments.Set("session_id", *h.creds.sessionID)
	}
	if name == "otto_db_query" && serverString(arguments, "node") == "" {
		if database := serverString(arguments, "database"); database != "" {
			arguments.Set("node", database)
		}
	}
	if name == "otto_git_pr_review" {
		if _, present := arguments.Get("pr_number"); !present {
			if number, present := arguments.Get("number"); present {
				arguments.Set("pr_number", number)
			}
		}
	}
	budget := outward.CallTimeout(short, arguments)
	envelope, err := h.json(ctx, http.MethodPost, "/mcp/otto-tools/invoke", serverObject(
		orderedjson.Entry{Key: "tool", Value: full}, orderedjson.Entry{Key: "arguments", Value: arguments}, orderedjson.Entry{Key: "wait_seconds", Value: json.Number("15")}), budget+15*time.Second)
	if err != nil {
		return nil, nil, err
	}
	executed, _ := serverValue(envelope, "executed").(bool)
	value, err := toolsGovernedNativeResult(short, envelope)
	// The native PR aggregate historically tolerates a failed reviews read, but
	// never a policy denial. Its separate PR read retains endpoint authorization.
	if err != nil {
		if name == "otto_git_pr_review" && executed {
			value = []any{}
		} else {
			return nil, nil, err
		}
	}
	if !executed {
		out, rows := toolsFinalize(value)
		return out, rows, nil
	}
	if twin != nil {
		return toolsTwinResult(args, twin, value)
	}
	e := func(key string, value any) orderedjson.Entry { return orderedjson.Entry{Key: key, Value: value} }
	switch name {
	case "otto_db_query":
		value = serverObject(e("connection_id", serverString(arguments, "connection_id")), e("result", value))
	case "otto_product_story":
		story := serverString(arguments, "story_id")
		inject, err := h.json(ctx, http.MethodGet, "/product/stories/"+outward.Segment(story)+"/inject", nil, toolsCallTimeout)
		if err != nil {
			inject = nil
		}
		value = serverObject(e("story_id", story), e("story", value), e("inject", inject))
	case "otto_git_pr_review":
		repo := serverString(arguments, "repo_id")
		number, err := toolsArgI64(arguments, "pr_number")
		if err != nil {
			return nil, nil, err
		}
		pr, err := h.json(ctx, http.MethodGet, "/repos/"+outward.Segment(repo)+"/prs/"+strconv.FormatInt(number, 10), nil, toolsCallTimeout)
		if err != nil {
			return nil, nil, err
		}
		value = serverObject(e("repo_id", repo), e("pr_number", json.Number(strconv.FormatInt(number, 10))), e("pull_request", pr), e("reviews", value))
	case "otto_list_connections":
		records, _ := serverValue(value, "items").([]any)
		connections := []any{}
		for _, record := range records {
			kind := serverString(record, "kind")
			switch kind {
			case "mysql", "postgres", "redis", "mongodb", "clickhouse":
			default:
				continue
			}
			if filter, ok := serverValue(arguments, "kind").(string); ok && filter != kind {
				continue
			}
			row := orderedjson.New()
			for _, key := range []string{"id", "name", "kind", "environment", "read_only", "workspace_id", "workspace_name"} {
				row.Set(key, orderedjson.Clone(serverValue(record, key)))
			}
			connections = append(connections, row)
		}
		value = serverObject(e("connections", connections))
	case "k8s_logs":
		text := serverString(value, "text")
		lines := int64(strings.Count(text, "\n"))
		if text != "" && !strings.HasSuffix(text, "\n") {
			lines++
		}
		out, _ := toolsFinalize(value)
		return out, &lines, nil
	}
	out, rows := toolsFinalize(value)
	return out, rows, nil
}
