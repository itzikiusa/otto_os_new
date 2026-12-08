package workspaces

import (
	"context"
	"encoding/json"

	"otto/internal/core"
)

func (r *Repo) UpdateContext(ctx context.Context, id string, req UpdateWorkspaceContextReq) (Workspace, error) {
	raw, err := json.Marshal(req)
	if err != nil {
		return Workspace{}, core.Error{Kind: core.Invalid, Detail: "workspace context: " + err.Error()}
	}
	decoded, err := decodeJSON(string(raw))
	if err != nil {
		return Workspace{}, err
	}
	fields := decoded.(map[string]any)
	delete(fields, "context_version")
	for _, key := range []string{"goal_md", "memory_md", "decisions_md", "references", "artifacts"} {
		if _, exists := fields[key]; exists && req.ContextVersion == nil {
			return Workspace{}, core.Error{Kind: core.Invalid, Detail: "context_version is required when editing workspace knowledge"}
		}
	}
	for attempt := 0; attempt < 8; attempt++ {
		var old string
		if err := r.store.Reader.QueryRowContext(ctx, "SELECT settings_json FROM workspaces WHERE id = ?", id).Scan(&old); err != nil {
			return Workspace{}, dbError("workspace", err)
		}
		decoded, err := decodeJSON(old)
		if err != nil {
			return Workspace{}, err
		}
		settings, ok := decoded.(map[string]any)
		if !ok {
			settings = make(map[string]any)
		}
		workspaceContext, ok := settings["context"].(map[string]any)
		if !ok {
			workspaceContext = make(map[string]any)
		}
		var version int64
		if number, ok := workspaceContext["context_version"].(json.Number); ok {
			if parsed, err := number.Int64(); err == nil {
				version = parsed
			}
		}
		if req.ContextVersion != nil && *req.ContextVersion != version {
			return Workspace{}, core.Error{Kind: core.Conflict, Detail: "workspace context changed; reload before saving"}
		}
		for key, value := range fields {
			workspaceContext[key] = value
		}
		workspaceContext["context_version"] = version + 1
		if err := validateWorkspaceContext(workspaceContext); err != nil {
			return Workspace{}, err
		}
		settings["context"] = workspaceContext
		encoded, err := encodeJSON(settings)
		if err != nil {
			return Workspace{}, err
		}
		changed, err := r.write(ctx, "update workspace context", "UPDATE workspaces SET settings_json = ? WHERE id = ? AND settings_json = ?", encoded, id, old)
		if err != nil {
			return Workspace{}, err
		}
		if changed == 1 {
			return r.Get(ctx, id)
		}
	}
	return Workspace{}, core.Error{Kind: core.Conflict, Detail: "workspace settings changed repeatedly; retry saving"}
}

func validateWorkspaceContext(workspaceContext map[string]any) error {
	total := 0
	for _, key := range []string{"extra_context_md", "goal_md", "memory_md", "decisions_md"} {
		text, _ := workspaceContext[key].(string)
		if len(text) > 32000 {
			return core.Error{Kind: core.Invalid, Detail: key + " exceeds 32 KB; use references for longer documents"}
		}
		total += len(text)
	}
	for _, key := range []string{"references", "artifacts"} {
		if items, ok := workspaceContext[key].([]any); ok {
			invalid := len(items) > 100
			for _, item := range items {
				text, ok := item.(string)
				if !ok || len(text) > 2000 {
					invalid = true
				}
				total += len(text)
			}
			if invalid {
				return core.Error{Kind: core.Invalid, Detail: key + " exceeds 100 entries of 2 KB"}
			}
		}
	}
	if total > 64*1024 {
		return core.Error{Kind: core.Invalid, Detail: "workspace knowledge must fit within 64 KB; use references for longer documents"}
	}
	return nil
}
