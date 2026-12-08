package selfcall

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"otto/internal/core"
	"otto/internal/mcp/outward"
	"otto/internal/orderedjson"
)

// UpsertRequestPreserving runs only after Runtime's enable/rules/approval
// stages. Its caller credential remains leased across every read and write.
// Native curl/collection/docs intent stays in the approved argument digest;
// stored request secrets never pass back through the session's arguments.
func UpsertRequestPreserving(ctx context.Context, client *http.Client, base, token string, args any) (any, error) {
	workspace, err := outward.ArgString(args, "workspace_id")
	if err != nil {
		return nil, err
	}
	intent, err := upsertObject(args)
	if err != nil {
		return nil, err
	}
	path := base + "/api/v1/workspaces/" + outward.Segment(workspace) + "/api-client"
	var stored any
	if id, ok := jsonField(intent, "request_id").(string); ok && id != "" {
		stored, err = SelfGet(ctx, client, token, path+"/requests/"+outward.Segment(id))
		if err != nil {
			return nil, err
		}
	} else if _, err := outward.ArgString(intent, "name"); err != nil {
		return nil, err
	}
	var parsed any
	if raw, present := intent.Get("curl"); present {
		curl, ok := raw.(string)
		if !ok {
			return nil, upsertInvalid("argument 'curl' must be a string")
		}
		if curl != "" {
			parsed, err = SelfPost(ctx, client, token, base+"/api/v1/api-client/import-curl", map[string]any{"curl": curl})
			if err != nil {
				return nil, err
			}
		}
	}
	// Preserve the native whitelist and precedence: stored, parsed curl, explicit
	// fields. Never copy stored auth or secret-specific persistence metadata.
	merged := orderedjson.New()
	for _, key := range []string{"name", "method", "url", "headers", "query", "body_mode", "body", "collection_id", "ssh_connection_id", "extras"} {
		if value := jsonField(stored, key); value != nil {
			merged.Set(key, orderedjson.Clone(value))
		}
	}
	for _, key := range []string{"method", "url", "headers", "query", "body_mode", "body", "auth"} {
		if value, present := upsertField(parsed, key); present {
			merged.Set(key, orderedjson.Clone(value))
		}
	}
	for _, key := range []string{"name", "method", "url", "headers", "query", "body_mode", "body", "auth", "collection_id", "ssh_connection_id", "extras"} {
		if value, present := intent.Get(key); present {
			merged.Set(key, orderedjson.Clone(value))
		}
	}
	if _, present := merged.Get("method"); !present {
		merged.Set("method", "GET")
	}
	if _, present := merged.Get("body_mode"); !present {
		merged.Set("body_mode", "none")
	}
	merged.Set("workspace_id", workspace)
	if id, present := intent.Get("request_id"); present {
		merged.Set("request_id", id)
	}
	if docs, present := intent.Get("docs_md"); present {
		if _, ok := docs.(string); !ok {
			return nil, upsertInvalid("argument 'docs_md' must be a string")
		}
		extras := orderedjson.New()
		if value, present := merged.Get("extras"); present && value != nil {
			extras, err = upsertObject(value)
			if err != nil {
				return nil, err
			}
		}
		if _, present := extras.Get("v"); !present {
			extras.Set("v", json.Number("1"))
		}
		extras.Set("docs_md", docs)
		merged.Set("extras", extras)
	}
	// Explicit collection_id, including null, takes precedence over a name.
	// A missing named collection is created only inside this approved execution.
	if _, present := intent.Get("collection_id"); !present {
		if raw, present := intent.Get("collection_name"); present {
			name, ok := raw.(string)
			if !ok {
				return nil, upsertInvalid("argument 'collection_name' must be a string")
			}
			if name != "" {
				id, err := upsertCollection(ctx, client, token, path, name)
				if err != nil {
					return nil, err
				}
				merged.Set("collection_id", id)
			}
		}
	}
	saved, err := RunTool(ctx, client, base, token, "api_upsert_request", merged)
	if err != nil {
		return nil, err
	}
	if id, ok := jsonField(saved, "id").(string); ok {
		return SelfGet(ctx, client, token, path+"/requests/"+outward.Segment(id)+"?shape=agent")
	}
	return saved, nil
}

func upsertInvalid(message string) error { return core.Error{Kind: core.Invalid, Detail: message} }
func upsertObject(value any) (*orderedjson.Object, error) {
	raw, err := orderedjson.Marshal(value)
	if err != nil {
		return nil, err
	}
	decoded, err := orderedjson.Decode(raw)
	if err != nil {
		return nil, err
	}
	object, ok := decoded.(*orderedjson.Object)
	if !ok {
		return nil, upsertInvalid("request arguments must be an object")
	}
	return object, nil
}
func upsertField(value any, key string) (any, bool) {
	if object, ok := value.(*orderedjson.Object); ok {
		return object.Get(key)
	}
	object, _ := value.(map[string]any)
	v, ok := object[key]
	return v, ok
}
func upsertASCIIEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range len(a) {
		x, y := a[i], b[i]
		if x >= 'A' && x <= 'Z' {
			x += 'a' - 'A'
		}
		if y >= 'A' && y <= 'Z' {
			y += 'a' - 'A'
		}
		if x != y {
			return false
		}
	}
	return true
}
func upsertCollection(ctx context.Context, client *http.Client, token, path, name string) (string, error) {
	overview, err := SelfGet(ctx, client, token, path+"/overview?kind=requests&q="+outward.Segment(name))
	if err != nil {
		return "", err
	}
	items, ok := jsonField(overview, "collections").([]any)
	if !ok {
		return "", upsertInvalid("daemon response missing collections array")
	}
	matches := []any{}
	for _, item := range items {
		if candidate, ok := jsonField(item, "name").(string); ok && upsertASCIIEqual(candidate, name) {
			matches = append(matches, item)
		}
	}
	if len(matches) > 1 {
		ids := []string{}
		for _, item := range matches {
			id, ok := jsonField(item, "id").(string)
			if !ok {
				id = "<missing id>"
			}
			ids = append(ids, id)
		}
		return "", upsertInvalid(fmt.Sprintf("ambiguous collection '%s': %s", name, strings.Join(ids, ", ")))
	}
	var collection any
	if len(matches) == 1 {
		collection = matches[0]
	} else {
		collection, err = SelfPost(ctx, client, token, path+"/collections", map[string]any{"name": name})
		if err != nil {
			return "", err
		}
	}
	id, ok := jsonField(collection, "id").(string)
	if !ok {
		return "", upsertInvalid("collection has no id")
	}
	return id, nil
}
