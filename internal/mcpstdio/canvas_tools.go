package mcpstdio

import (
	"context"
	"encoding/json"
	"fmt"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"net/http"
	"strconv"
	"strings"

	"otto/internal/mcp/outward"
	"otto/internal/orderedjson"
)

func toolsRunCanvas(ctx context.Context, h *toolsHTTP, name string, args any) (any, *int64, error) {
	request := func(method, path string, body any) (any, error) {
		return h.json(ctx, method, path, body, toolsCallTimeout)
	}
	get := func(path string) (any, error) { return request(http.MethodGet, path, nil) }
	finish := func(value any, err error) (any, *int64, error) {
		if err != nil {
			return nil, nil, err
		}
		out, rows := toolsFinalize(value)
		return out, rows, nil
	}
	e := func(key string, value any) orderedjson.Entry { return orderedjson.Entry{Key: key, Value: value} }
	switch name {
	case "canvas_list_scenes":
		selected, err := toolsOptionalString(args, "workspace_id")
		if err != nil {
			return nil, nil, err
		}
		if selected == nil || *selected == "" {
			selected = h.creds.workspaceID
		}
		if selected == nil {
			return nil, nil, fmt.Errorf("no workspace context (OTTO_WORKSPACE_ID unset); pass `workspace_id`")
		}
		scenes, err := get("/workspaces/" + outward.Segment(*selected) + "/canvas/scenes")
		return finish(serverObject(e("workspace_id", *selected), e("scenes", scenes)), err)
	case "canvas_get_scene":
		id, err := toolsArgString(args, "scene_id")
		if err != nil {
			return nil, nil, err
		}
		scene, err := get("/canvas/scenes/" + outward.Segment(id))
		return finish(serverObject(e("scene_id", id), e("scene", scene)), err)
	case "canvas_create_scene":
		if h.creds.workspaceID == nil {
			return nil, nil, fmt.Errorf("no workspace context (OTTO_WORKSPACE_ID unset); cannot create a scene")
		}
		ws := *h.creds.workspaceID
		title, err := toolsArgString(args, "title")
		if err != nil {
			return nil, nil, err
		}
		format := serverString(args, "format")
		if format == "" {
			format = "mermaid"
		}
		if format != "mermaid" && format != "d2" && format != "excalidraw" {
			return nil, nil, fmt.Errorf("invalid format `%s` — must be one of: mermaid | d2 | excalidraw", format)
		}
		source := serverString(args, "source")
		if source == "" && format == "excalidraw" {
			source = `{"type":"excalidraw","version":2,"source":"otto","elements":[]}`
		}
		body := serverObject(e("title", title), e("doc", serverObject(e("type", "otto-canvas"), e("version", json.Number("1")), e("format", format), e("source", source))))
		if section := serverString(args, "section"); section != "" {
			body.Set("section", section)
		}
		created, err := request(http.MethodPost, "/workspaces/"+outward.Segment(ws)+"/canvas/scenes", body)
		if err != nil {
			return nil, nil, err
		}
		id, ok := serverValue(created, "id").(string)
		if !ok {
			return nil, nil, fmt.Errorf("daemon did not return a scene id")
		}
		if h.creds.sessionID != nil {
			_, _ = request(http.MethodPost, "/sessions/"+outward.Segment(*h.creds.sessionID)+"/canvas-refs", serverObject(e("scene_id", id)))
		}
		return finish(serverObject(e("scene_id", id), e("workspace_id", ws)), nil)
	case "canvas_update_scene":
		id, err := toolsArgString(args, "scene_id")
		if err != nil {
			return nil, nil, err
		}
		source, err := toolsArgString(args, "source")
		if err != nil {
			return nil, nil, err
		}
		path := "/canvas/scenes/" + outward.Segment(id)
		existing, err := get(path)
		if err != nil {
			return nil, nil, err
		}
		doc, _ := orderedjson.Decode([]byte(serverString(existing, "doc_json")))
		format, ok := serverValue(doc, "format").(string)
		if !ok {
			format = "mermaid"
		}
		next := serverObject(e("type", "otto-canvas"), e("version", json.Number("1")), e("format", format), e("source", source))
		if sketch, ok := serverField(doc, "sketch"); ok {
			next.Set("sketch", orderedjson.Clone(sketch))
		}
		_, err = request(http.MethodPut, path+"?summary=true", serverObject(e("doc", next)))
		return finish(serverObject(e("ok", true), e("format", format)), err)
	case "workbench_list", "workbench_get", "workbench_write":
		if h.creds.workspaceID == nil || *h.creds.workspaceID == "" {
			return nil, nil, fmt.Errorf("no workspace context (OTTO_WORKSPACE_ID unset)")
		}
		ws := *h.creds.workspaceID
		base := "/workspaces/" + outward.Segment(ws) + "/workbench/docs"
		findByName := func(want string) (*string, error) {
			docs, err := get(base)
			if err != nil {
				return nil, err
			}
			rows, _ := docs.([]any)
			for _, doc := range rows {
				if serverString(doc, "name") == want {
					if id, ok := serverValue(doc, "id").(string); ok {
						return &id, nil
					}
					return nil, nil
				}
			}
			return nil, nil
		}
		switch name {
		case "workbench_list":
			path := base
			if trash, _ := serverValue(args, "trash").(bool); trash {
				path += "?trash=true"
			}
			docs, err := get(path)
			if err != nil {
				return nil, nil, err
			}
			query, err := toolsOptionalString(args, "query")
			if err != nil {
				return nil, nil, err
			}
			if query != nil && *query != "" {
				if rows, ok := docs.([]any); ok {
					filtered := []any{}
					q := cases.Lower(language.Und).String(*query)
					for _, row := range rows {
						if n, ok := serverValue(row, "name").(string); ok && strings.Contains(cases.Lower(language.Und).String(n), q) {
							filtered = append(filtered, row)
						}
					}
					docs = filtered
				}
			}
			return finish(serverObject(e("workspace_id", ws), e("docs", docs)), nil)
		case "workbench_get":
			id, err := toolsOptionalString(args, "doc_id")
			if err != nil {
				return nil, nil, err
			}
			if id == nil || *id == "" {
				want, argErr := toolsArgString(args, "name")
				if argErr != nil {
					return nil, nil, argErr
				}
				id, err = findByName(want)
				if err != nil {
					return nil, nil, err
				}
				if id == nil {
					return nil, nil, fmt.Errorf("no workbench file named `%s`", want)
				}
			}
			path := base + "/" + outward.Segment(*id)
			readPath := path
			if revision, ok := toolsJSONI64(serverValue(args, "revision")); ok {
				readPath += "/revisions/" + strconv.FormatInt(revision, 10)
			}
			out, err := get(readPath)
			if err != nil {
				return nil, nil, err
			}
			if history, _ := serverValue(args, "history").(bool); history {
				limit := int64(100)
				if value, present := serverField(args, "history_limit"); present {
					var ok bool
					limit, ok = toolsJSONI64(value)
					if !ok {
						return nil, nil, fmt.Errorf("history_limit must be an integer")
					}
					if limit < 1 {
						limit = 1
					}
					if limit > 200 {
						limit = 200
					}
				}
				historyPath := path + "/revisions?limit=" + strconv.FormatInt(limit, 10)
				if value, present := serverField(args, "before_seq"); present {
					before, ok := toolsJSONI64(value)
					if !ok {
						return nil, nil, fmt.Errorf("before_seq must be an integer")
					}
					historyPath += "&before_seq=" + strconv.FormatInt(before, 10)
				}
				revisions, err := get(historyPath)
				if err != nil {
					return nil, nil, err
				}
				rows, ok := revisions.([]any)
				if !ok {
					return nil, nil, fmt.Errorf("invalid workbench history response")
				}
				var object *orderedjson.Object
				if out == nil {
					object = orderedjson.New()
				} else {
					object, ok = out.(*orderedjson.Object)
					if !ok {
						return nil, nil, sourceTaskDrop{}
					}
				}
				var next any
				if int64(len(rows)) == limit {
					next = orderedjson.Clone(serverValue(rows[len(rows)-1], "seq"))
				}
				object.Set("next_before_seq", next)
				object.Set("revisions", revisions)
				out = object
			}
			return finish(out, nil)
		default:
			content, err := toolsStringAllowEmpty(args, "content")
			if err != nil {
				return nil, nil, err
			}
			language, err := toolsOptionalString(args, "language")
			if err != nil {
				return nil, nil, err
			}
			id, err := toolsOptionalString(args, "doc_id")
			if err != nil {
				return nil, nil, err
			}
			docName, err := toolsOptionalString(args, "name")
			if err != nil {
				return nil, nil, err
			}
			if id == nil || *id == "" {
				if docName == nil || *docName == "" {
					return nil, nil, fmt.Errorf("pass `doc_id` or `name`")
				}
				id, err = findByName(*docName)
				if err != nil {
					return nil, nil, err
				}
			}
			var body *orderedjson.Object
			method, path := http.MethodPost, base
			created := id == nil
			if !created {
				method, path = http.MethodPatch, base+"/"+outward.Segment(*id)
				body = serverObject(e("content", content), e("checkpoint", true))
			} else {
				scope, err := toolsOptionalString(args, "scope")
				if err != nil {
					return nil, nil, err
				}
				var scopeValue any
				if scope != nil && *scope != "" {
					scopeValue = *scope
				}
				title := ""
				if docName != nil {
					title = *docName
				}
				body = serverObject(e("name", title), e("content", content), e("scope", scopeValue))
			}
			if language != nil && *language != "" {
				body.Set("language", *language)
			}
			doc, err := request(method, path, body)
			if err != nil {
				return nil, nil, err
			}
			if created {
				if object, ok := doc.(*orderedjson.Object); ok {
					doc = objectSwapRemove(object, "content")
				}
			}
			return finish(serverObject(e("ok", true), e("created", created), e("doc", doc)), nil)
		}
	default:
		return nil, nil, fmt.Errorf("unknown tool `%s`", name)
	}
}
func toolsOptionalString(args any, key string) (*string, error) {
	value, present := serverField(args, key)
	if !present {
		return nil, nil
	}
	if text, ok := value.(string); ok {
		return &text, nil
	}
	return nil, fmt.Errorf("argument `%s` must be a string", key)
}
func toolsStringAllowEmpty(args any, key string) (string, error) {
	value, present := serverField(args, key)
	if !present {
		return "", fmt.Errorf("missing required string argument `%s`", key)
	}
	if text, ok := value.(string); ok {
		return text, nil
	}
	return "", fmt.Errorf("argument `%s` must be a string", key)
}
func toolsJSONI64(value any) (int64, bool) {
	n, ok := value.(json.Number)
	if !ok {
		return 0, false
	}
	v, err := strconv.ParseInt(string(n), 10, 64)
	return v, err == nil
}
