package outward

import "fmt"

func (b *routeBuilder) allowEmpty(key string) string {
	value, err := ArgStringAllowEmpty(b.args, key)
	if b.err == nil {
		b.err = err
	}
	return value
}
func (b *routeBuilder) nonNull(body map[string]any, keys ...string) {
	for _, key := range keys {
		if value, ok := b.value(key); ok && value != nil {
			body[key] = cloneValue(value)
		}
	}
}
func vaultDesignRoute(tool string, args any) (SelfCall, error) {
	b := routeBuilder{args: args}
	switch tool {
	case "list_memory":
		path := b.path("/api/v1/workspaces/%s/memories", "workspace_id")
		parts := []string{}
		for _, key := range []string{"collection", "story_id"} {
			if value, ok := b.text(key); ok && value != "" {
				parts = append(parts, key+"="+Segment(value))
			}
		}
		if len(parts) > 0 {
			path += "?" + joinQuery(parts)
		}
		return b.finish("GET", path, nil)
	case "search_memory":
		path := b.path("/api/v1/workspaces/%s/memory/search", "workspace_id")
		k := uint64(20)
		if value := U64Lenient(objectValue(args, "k")); value != nil {
			k = *value
		}
		return b.finish("POST", path, map[string]any{"text": b.required("query"), "k": k})
	case "vault_list":
		return b.finish("GET", b.path("/api/v1/workspaces/%s/vault/vaults", "workspace_id"), nil)
	case "vault_dir", "vault_read", "vault_search", "vault_backlinks", "vault_tags", "vault_graph", "vault_okf_validate", "vault_write", "vault_write_file", "vault_rename", "vault_delete":
		workspace := b.required("workspace_id")
		vault := b.integer("vault_id")
		base := fmt.Sprintf("/api/v1/workspaces/%s/vault/vaults/%d", Segment(workspace), vault)
		switch tool {
		case "vault_dir":
			path, _ := b.text("path")
			return b.finish("GET", base+"/dir?path="+Segment(path), nil)
		case "vault_read", "vault_backlinks", "vault_delete":
			suffix, method := "note", "GET"
			if tool == "vault_backlinks" {
				suffix = "backlinks"
			}
			if tool == "vault_delete" {
				method = "DELETE"
			}
			return b.finish(method, base+"/"+suffix+"?path="+Segment(b.required("path")), nil)
		case "vault_search":
			limit := uint64(20)
			if value := U64Lenient(objectValue(args, "limit")); value != nil {
				limit = *value
			}
			return b.finish("POST", base+"/search", map[string]any{"query": b.required("query"), "limit": limit})
		case "vault_tags":
			return b.finish("GET", base+"/tags", nil)
		case "vault_graph":
			focus, _ := b.text("path")
			mode, _ := b.text("mode")
			if mode == "" {
				mode = "full"
				if focus != "" {
					mode = "local"
				}
			}
			path := base + "/graph?mode=" + Segment(mode)
			if focus != "" {
				path += "&path=" + Segment(focus)
			}
			if depth := U64Lenient(objectValue(args, "depth")); depth != nil {
				path += fmt.Sprintf("&depth=%d", *depth)
			}
			return b.finish("GET", path, nil)
		case "vault_okf_validate":
			return b.finish("POST", base+"/okf/validate", map[string]any{})
		case "vault_write", "vault_write_file":
			path := b.required("path")
			content := b.allowEmpty("content")
			body := map[string]any{"path": path, "content": content}
			b.strings(body, false, "if_hash")
			suffix := "note"
			if tool == "vault_write_file" {
				suffix = "file"
			}
			return b.finish("PUT", base+"/"+suffix, body)
		case "vault_rename":
			from, to := b.required("from"), b.required("to")
			return b.finish("POST", base+"/rename", map[string]any{"from": from, "to": to})
		}
	case "design_list":
		return b.finish("GET", b.optionalQuery("/api/v1/design/artifacts", QueryPair{"workspace_id", "workspace_id"}, QueryPair{"project_id", "project_id"}, QueryPair{"studio", "studio"}, QueryPair{"format", "format"}, QueryPair{"status", "status"}, QueryPair{"story_id", "story_id"}, QueryPair{"limit", "limit"}, QueryPair{"cursor", "cursor"}), nil)
	case "list_design_projects":
		return b.finish("GET", b.optionalQuery("/api/v1/design/projects", QueryPair{"workspace_id", "workspace_id"}, QueryPair{"include_archived", "include_archived"}), nil)
	case "design_get":
		path := b.path("/api/v1/design/artifacts/%s", "artifact_id")
		content := true
		if value, ok := objectValue(args, "include_content").(bool); ok {
			content = value
		}
		path += fmt.Sprintf("?content=%t", content)
		if version, ok := b.text("version"); ok && version != "" {
			path += "&version=" + Segment(version)
		}
		return b.finish("GET", path, nil)
	case "design_links":
		path := b.path("/api/v1/design/artifacts/%s/links", "artifact_id")
		dir, _ := b.text("dir")
		if dir == "" {
			dir = "both"
		}
		return b.finish("GET", path+"?dir="+Segment(dir), nil)
	case "design_search":
		path := "/api/v1/design/search?q=" + Segment(b.required("query"))
		query := OptQuery(args, []QueryPair{{"workspace_id", "workspace_id"}, {"studio", "studio"}, {"format", "format"}, {"status", "status"}, {"story_id", "story_id"}, {"project_id", "project_id"}, {"limit", "limit"}})
		if query != "" {
			path += "&" + query
		}
		return b.finish("GET", path, nil)
	case "design_assist":
		path := b.path("/api/v1/design/artifacts/%s/assist", "artifact_id")
		body := map[string]any{"prompt": b.required("prompt")}
		b.nonNull(body, "mode", "references", "selection")
		return b.finish("POST", path, body)
	case "design_link":
		path := b.path("/api/v1/design/artifacts/%s/links", "artifact_id")
		body := map[string]any{}
		for _, key := range []string{"rel", "dst_kind", "dst_id"} {
			body[key] = b.required(key)
		}
		b.strings(body, true, "dst_node", "src_node", "policy", "pinned_version_id")
		return b.finish("POST", path, body)
	}
	return SelfCall{}, unknownTool(tool)
}
