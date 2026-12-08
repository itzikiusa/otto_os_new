package mcpstdio

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"otto/internal/mcp/outward"
	"otto/internal/orderedjson"
)

// toolsRunData preserves the seven source run_data_tool branches. Reference
// resolution belongs to the caller, before this endpoint-specific dispatch.
func toolsRunData(ctx context.Context, h *toolsHTTP, name string, args any) (any, *int64, error) {
	get := func(path string) (any, error) { return h.json(ctx, http.MethodGet, path, nil, toolsCallTimeout) }
	post := func(path string, body any) (any, error) {
		return h.json(ctx, http.MethodPost, path, body, toolsCallTimeout)
	}
	finish := func(value any, err error) (any, *int64, error) {
		if err != nil {
			return nil, nil, err
		}
		out, rows := toolsFinalize(value)
		return out, rows, nil
	}
	e := func(key string, value any) orderedjson.Entry { return orderedjson.Entry{Key: key, Value: value} }
	switch name {
	case "otto_list_connections":
		raw, err := get(toolsDirectoryPath("connection", args, h.creds.workspaceID))
		if err != nil {
			return nil, nil, err
		}
		items := []any{}
		records, _ := serverValue(raw, "items").([]any)
		kindFilter, hasFilter := serverValue(args, "kind").(string)
		for _, record := range records {
			kind := serverString(record, "kind")
			switch kind {
			case "mysql", "postgres", "redis", "mongodb", "clickhouse":
			default:
				continue
			}
			if hasFilter && kind != kindFilter {
				continue
			}
			row := orderedjson.New()
			for _, key := range []string{"id", "name", "kind", "environment", "read_only", "workspace_id", "workspace_name"} {
				row.Set(key, orderedjson.Clone(serverValue(record, key)))
			}
			items = append(items, row)
		}
		return finish(serverObject(e("connections", items)), nil)
	case "otto_db_schema", "otto_db_children", "otto_db_object", "otto_db_query":
		conn, err := toolsArgString(args, "connection_id")
		if err != nil {
			return nil, nil, err
		}
		base := "/connections/" + outward.Segment(conn) + "/db/"
		out := serverObject(e("connection_id", conn))
		var raw any
		switch name {
		case "otto_db_schema":
			raw, err = get(base + "schema")
			out.Set("schema", raw)
		case "otto_db_children", "otto_db_object":
			path, pathErr := toolsArgString(args, "path")
			if pathErr != nil {
				return nil, nil, pathErr
			}
			body := serverObject(e("path", path))
			out.Set("path", path)
			if name == "otto_db_children" {
				if filter, ok := serverValue(args, "filter").(string); ok && filter != "" {
					body.Set("filter", filter)
				}
				raw, err = post(base+"schema/children", body)
				out.Set("children", raw)
			} else {
				raw, err = post(base+"object", body)
				out.Set("object", raw)
			}
		case "otto_db_query":
			statement, statementErr := toolsArgString(args, "statement")
			if statementErr != nil {
				return nil, nil, statementErr
			}
			body := serverObject(e("statement", statement))
			node := serverString(args, "node")
			if node == "" {
				node = serverString(args, "database")
			}
			if node != "" {
				body.Set("node", node)
			}
			if max := outward.U64Lenient(serverValue(args, "max_rows")); max != nil {
				body.Set("max_rows", json.Number(strconv.FormatUint(*max, 10)))
			}
			// This source endpoint enforces read-only execution before any DB driver.
			raw, err = post(base+"mcp-query", body)
			out.Set("result", raw)
		}
		return finish(out, err)
	case "otto_git_pr_review":
		repo, err := toolsArgString(args, "repo_id")
		if err != nil {
			return nil, nil, err
		}
		number, err := toolsArgI64(args, "pr_number")
		if err != nil {
			return nil, nil, err
		}
		path := "/repos/" + outward.Segment(repo) + "/prs/" + strconv.FormatInt(number, 10)
		pr, err := get(path)
		if err != nil {
			return nil, nil, err
		}
		reviews, err := get(path + "/reviews")
		if err != nil {
			reviews = []any{}
		}
		return finish(serverObject(e("repo_id", repo), e("pr_number", json.Number(strconv.FormatInt(number, 10))), e("pull_request", pr), e("reviews", reviews)), nil)
	case "otto_product_story":
		story, err := toolsArgString(args, "story_id")
		if err != nil {
			return nil, nil, err
		}
		path := "/product/stories/" + outward.Segment(story)
		record, err := get(path)
		if err != nil {
			return nil, nil, err
		}
		inject, err := get(path + "/inject")
		if err != nil {
			inject = nil
		}
		return finish(serverObject(e("story_id", story), e("story", record), e("inject", inject)), nil)
	default:
		return nil, nil, fmt.Errorf("unknown tool `%s`", name)
	}
}

func toolsArgI64(args any, key string) (int64, error) {
	var text string
	switch value := serverValue(args, key).(type) {
	case json.Number:
		text = string(value)
	case string:
		text = strings.TrimSpace(value)
	}
	if text != "" {
		if value, err := strconv.ParseInt(text, 10, 64); err == nil {
			return value, nil
		}
	}
	return 0, fmt.Errorf("missing required integer argument `%s`", key)
}
