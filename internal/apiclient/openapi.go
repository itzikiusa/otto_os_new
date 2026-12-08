package apiclient

import (
	"strings"
	"unicode"
)

func EnabledKV(v any) [][2]string {
	out := [][2]string{}
	if rows, ok := v.([]any); ok {
		for _, row := range rows {
			m, ok := row.(map[string]any)
			if !ok {
				continue
			}
			if enabled, ok := m["enabled"].(bool); ok && !enabled {
				continue
			}
			k := stringField(m, "key", "")
			if k != "" {
				out = append(out, [2]string{k, stringField(m, "value", "")})
			}
		}
	}
	return out
}
func urlPath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	rest := trimmed
	if _, after, ok := strings.Cut(trimmed, "://"); ok {
		rest = after
	}
	if cut := strings.IndexAny(rest, "?#"); cut >= 0 {
		rest = rest[:cut]
	}
	if _, path, ok := strings.Cut(rest, "/"); ok {
		return "/" + path
	}
	if strings.Contains(trimmed, "://") {
		return "/"
	}
	return "/" + rest
}

// CollectionToOpenAPI exports examples and safe metadata only. Secret auth
// members and request scripts are deliberately outside this export surface.
func CollectionToOpenAPI(collection Collection, requests []Request) map[string]any {
	paths := map[string]any{}
	for _, req := range requests {
		method := strings.ToLower(req.Method)
		if !strings.Contains("|get|put|post|delete|options|head|patch|trace|", "|"+method+"|") {
			continue
		}
		path := urlPath(req.URL)
		slug := strings.Map(func(c rune) rune {
			if unicode.IsLetter(c) || unicode.Is(unicode.Other_Alphabetic, c) || unicode.IsNumber(c) {
				return c
			}
			return '_'
		}, path)
		op := map[string]any{"summary": req.Name, "operationId": method + slug, "responses": map[string]any{"default": map[string]any{"description": "Default response"}}}
		if extras, ok := req.Extras.(map[string]any); ok {
			exportExtras(op, extras)
		}
		params := []any{}
		for _, kind := range []string{"query", "header"} {
			v := req.Query
			if kind == "header" {
				v = req.Headers
			}
			for _, kv := range EnabledKV(v) {
				lower := strings.ToLower(kv[0])
				if kind == "header" && (lower == "content-type" || lower == "accept" || IsSensitiveHeader(kv[0])) {
					continue
				}
				params = append(params, map[string]any{"name": kv[0], "in": kind, "required": false, "schema": map[string]any{"type": "string"}, "example": kv[1]})
			}
		}
		if len(params) > 0 {
			op["parameters"] = params
		}
		if strings.TrimSpace(req.Body) != "" && req.BodyMode != "none" {
			media := "text/plain"
			var example any = req.Body
			switch req.BodyMode {
			case "json", "graphql":
				media = "application/json"
				var v any
				if decodeWireValue([]byte(req.Body), &v) == nil {
					example = v
				}
			case "form":
				media = "application/x-www-form-urlencoded"
			}
			op["requestBody"] = map[string]any{"content": map[string]any{media: map[string]any{"example": example}}}
		}
		item, ok := paths[path].(map[string]any)
		if !ok {
			item = map[string]any{}
			paths[path] = item
		}
		item[method] = op
	}
	return map[string]any{"openapi": "3.0.3", "info": map[string]any{"title": collection.Name, "version": "1.0.0"}, "paths": paths}
}
func exportExtras(op, extras map[string]any) {
	if docs, ok := extras["docs_md"].(string); ok && strings.TrimSpace(docs) != "" {
		op["description"] = docs
	}
	if settings, ok := extras["settings"].(map[string]any); ok {
		op["x-otto-settings"] = settings
	}
	if gql, ok := extras["graphql_variables"].(string); ok && strings.TrimSpace(gql) != "" {
		op["x-otto-graphql-variables"] = gql
	}
}
