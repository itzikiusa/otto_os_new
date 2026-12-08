// Package openapi exports a named saved request collection as OpenAPI 3.0.3.
package openapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"unicode"
)

type savedRequest struct {
	Name     string          `json:"name"`
	Method   string          `json:"method"`
	URL      string          `json:"url"`
	Headers  json.RawMessage `json:"headers"`
	Query    json.RawMessage `json:"query"`
	BodyMode string          `json:"body_mode"`
	Body     string          `json:"body"`
	Extras   json.RawMessage `json:"extras"`
}

type Input struct {
	Collection *struct {
		Name string `json:"name"`
	} `json:"collection"`
	Requests []savedRequest `json:"requests"`
}

type parameter struct {
	Name     string            `json:"name"`
	In       string            `json:"in"`
	Required bool              `json:"required"`
	Schema   map[string]string `json:"schema"`
	Example  string            `json:"example"`
}

// Export uses saved collection data that the daemon has authorized.
func (request Input) Export() (any, error) {
	if request.Collection == nil {
		return nil, errors.New("invalid OpenAPI export input")
	}
	paths := make(map[string]map[string]any)
	for _, req := range request.Requests {
		method := strings.ToLower(req.Method)
		switch method {
		case "get", "put", "post", "delete", "options", "head", "patch", "trace":
		default:
			continue
		}
		path := urlPath(req.URL)
		if paths[path] == nil {
			paths[path] = make(map[string]any)
		}
		paths[path][method] = operation(req, method, path)
	}
	return map[string]any{
		"openapi": "3.0.3",
		"info":    map[string]string{"title": request.Collection.Name, "version": "1.0.0"},
		"paths":   paths,
	}, nil
}

func operation(req savedRequest, method, path string) map[string]any {
	id := method + strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.Is(unicode.Other_Alphabetic, r) {
			return r
		}
		return '_'
	}, path)
	op := map[string]any{
		"summary":     req.Name,
		"operationId": id,
		"responses":   map[string]any{"default": map[string]string{"description": "Default response"}},
	}
	var extras map[string]json.RawMessage
	if json.Unmarshal(req.Extras, &extras) == nil {
		if docs := readString(extras["docs_md"]); strings.TrimSpace(docs) != "" {
			op["description"] = docs
		}
		if settings := bytes.TrimSpace(extras["settings"]); len(settings) > 0 && settings[0] == '{' {
			op["x-otto-settings"] = json.RawMessage(settings)
		}
		if variables := readString(extras["graphql_variables"]); strings.TrimSpace(variables) != "" {
			op["x-otto-graphql-variables"] = variables
		}
	}

	params := append(parameters(req.Query, "query"), parameters(req.Headers, "header")...)
	if len(params) > 0 {
		op["parameters"] = params
	}
	if req.BodyMode != "none" && strings.TrimSpace(req.Body) != "" {
		mediaType, example := bodyExample(req.BodyMode, req.Body)
		op["requestBody"] = map[string]any{
			"content": map[string]any{mediaType: map[string]any{"example": example}},
		}
	}
	return op
}

func parameters(input json.RawMessage, in string) []parameter {
	var rows []json.RawMessage
	if json.Unmarshal(input, &rows) != nil {
		return nil
	}
	var out []parameter
	for _, data := range rows {
		var row map[string]json.RawMessage
		if json.Unmarshal(data, &row) != nil {
			continue
		}
		key := readString(row["key"])
		if key == "" || string(bytes.TrimSpace(row["enabled"])) == "false" {
			continue
		}
		if in == "header" {
			switch strings.ToLower(key) {
			case "content-type", "accept", "authorization":
				continue
			}
		}
		out = append(out, parameter{Name: key, In: in, Example: readString(row["value"]), Schema: map[string]string{"type": "string"}})
	}
	return out
}

func readString(data json.RawMessage) string {
	var value string
	_ = json.Unmarshal(data, &value)
	return value
}

func bodyExample(mode, body string) (string, any) {
	switch mode {
	case "json", "graphql":
		raw := json.RawMessage(body)
		var decoded any
		if json.Unmarshal(raw, &decoded) == nil && withinExampleDepth(decoded, 127) {
			return "application/json", raw
		}
		return "application/json", body
	case "form":
		return "application/x-www-form-urlencoded", body
	default:
		return "text/plain", body
	}
}

// Keep the donor decoder's nesting bound. Preserve the original JSON so
// validating a large integer as float64 cannot round the exported example.
func withinExampleDepth(value any, remaining int) bool {
	switch typed := value.(type) {
	case []any:
		if remaining == 0 {
			return false
		}
		for _, child := range typed {
			if !withinExampleDepth(child, remaining-1) {
				return false
			}
		}
	case map[string]any:
		if remaining == 0 {
			return false
		}
		for _, child := range typed {
			if !withinExampleDepth(child, remaining-1) {
				return false
			}
		}
	}
	return true
}

func urlPath(raw string) string {
	rest := strings.TrimSpace(raw)
	_, afterScheme, absolute := strings.Cut(rest, "://")
	if absolute {
		rest = afterScheme
	}
	if end := strings.IndexAny(rest, "?#"); end >= 0 {
		rest = rest[:end]
	}
	if _, path, found := strings.Cut(rest, "/"); found {
		return "/" + path
	}
	if absolute {
		return "/"
	}
	return "/" + rest
}
