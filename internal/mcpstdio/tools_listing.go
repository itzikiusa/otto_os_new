package mcpstdio

import (
	"otto/internal/mcp/profiles"
	"otto/internal/mcp/uicommands"
	"otto/internal/orderedjson"
	"strings"
	"sync"
)

const toolsUIRequestControl = "otto_ui_request_control"

var toolsGovernedIndex = sync.OnceValues(func() (map[string]map[string]any, error) {
	result := map[string]map[string]any{}
	for _, spec := range nativeGovernedSpecs() {
		full, _ := spec["name"].(string)
		result["otto_"+strings.TrimPrefix(full, "otto.")] = spec
	}
	return result, nil
})

// Immutable private catalog reference: callers clone values before mutation.
func toolsGovernedSpec(name string) (map[string]any, error) {
	index, err := toolsGovernedIndex()
	if err != nil {
		return nil, err
	}
	return index[name], nil
}

// Canonical projections never disappear because a legacy native name exists.
// Legacy names retain their business adapters, but share canonical authority.
func toolsNativeGovernedSpec(name string) (map[string]any, error) {
	if spec, err := toolsGovernedSpec(name); err != nil || spec != nil {
		return spec, err
	}
	rows, err := routingRows("aliases")
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		pair := row.([]any)
		if pair[1] == name {
			return toolsGovernedSpec("otto_" + pair[0].(string))
		}
	}
	return nil, nil
}

var toolsNativeNames = sync.OnceValues(func() (map[string]bool, error) {
	tools, err := nativeCatalog()
	if err != nil {
		return nil, err
	}
	names := map[string]bool{}
	for _, tool := range tools {
		names[serverString(tool, "name")] = true
	}
	return names, nil
})

func toolsNativeName(name string) (bool, error) {
	names, err := toolsNativeNames()
	if err != nil {
		return false, err
	}
	return names[name], nil
}
func toolsSourceCatalog(source *string) ([]any, error) {
	tools, err := nativeCatalog()
	if err != nil {
		return nil, err
	}
	out := make([]any, 0, len(tools))
	reviewer := source != nil && *source == "vault-docs-review"
	for _, tool := range tools {
		name := serverString(tool, "name")
		if (source == nil || *source != "assistant") && strings.HasPrefix(name, "assistant_") {
			continue
		}
		if reviewer && !toolsReviewerRead(name) {
			continue
		}
		out = append(out, tool)
	}
	return toolsScopeListing(out, source)
}
func toolsReviewerRead(name string) bool {
	switch name {
	case "otto_vault_list", "otto_vault_dir", "otto_vault_read", "otto_vault_search", "otto_vault_backlinks", "otto_vault_tags", "otto_vault_graph", "otto_vault_okf_validate":
		return true
	}
	return false
}
func toolsScopeListing(tools []any, source *string) ([]any, error) {
	if source == nil {
		return tools, nil
	}
	narrow, err := toolsMetadataContains("narrow_sources", *source)
	if err != nil {
		return nil, err
	}
	if !narrow {
		return tools, nil
	}
	prefixes, err := routingRows("narrow_hidden_prefixes")
	if err != nil {
		return nil, err
	}
	out := make([]any, 0, len(tools))
	for _, tool := range tools {
		name, ok := serverValue(tool, "name").(string)
		if !ok {
			continue
		}
		hidden := false
		for _, prefix := range prefixes {
			if strings.HasPrefix(name, prefix.(string)) {
				hidden = true
				break
			}
		}
		if !hidden {
			out = append(out, tool)
		}
	}
	return out, nil
}
func toolsGovernedListing(enabled []string, granted bool) ([]any, error) {
	names := map[string]bool{}
	for _, name := range enabled {
		names[name] = true
	}
	out := []any{}
	for _, spec := range nativeGovernedSpecs() {
		full, _ := spec["name"].(string)
		name := "otto_" + strings.TrimPrefix(full, "otto.")
		if !names[full] || (!granted && toolsIsUITool(full)) {
			continue
		}
		proxy, err := toolsGovernedSpec(name)
		if err != nil {
			return nil, err
		}
		if proxy == nil {
			continue
		}
		out = append(out, serverObject(orderedjson.Entry{Key: "name", Value: name}, orderedjson.Entry{Key: "description", Value: orderedjson.Clone(spec["description"])}, orderedjson.Entry{Key: "inputSchema", Value: orderedjson.Clone(spec["inputSchema"])}))
	}
	if !granted && names["otto.ui_state"] {
		out = append(out, serverObject(orderedjson.Entry{Key: "name", Value: toolsUIRequestControl}, orderedjson.Entry{Key: "description", Value: "Ask the person to let you drive the Otto app's UI (open pages, run queries, use the API client, browser, git…) for this session. Otto shows them an Allow prompt; once they allow it, the full set of otto_ui_* tools appears in your tool list. Call it only when the task needs the Otto UI."}, orderedjson.Entry{Key: "inputSchema", Value: serverObject(orderedjson.Entry{Key: "type", Value: "object"}, orderedjson.Entry{Key: "properties", Value: orderedjson.New()})}))
	}
	return out, nil
}
func toolsIsUITool(full string) bool { return uicommands.IsUITool(strings.TrimPrefix(full, "otto.")) }
func toolsEnabledPath(profiles *string) string {
	path := "/mcp/otto-server/enabled"
	if profiles == nil {
		return path
	}
	ids := []string{}
	for _, part := range strings.Split(*profiles, ",") {
		var out strings.Builder
		for _, r := range strings.TrimSpace(part) {
			if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
				out.WriteRune(r)
			}
		}
		if out.Len() > 0 {
			ids = append(ids, out.String())
		}
	}
	return path + "?profiles=" + strings.Join(ids, ",")
}
func toolsParseFilter(answer any) *profiles.Filter {
	// Standalone external server only consults filters when explicitly asked;
	// the session's source parse hook always attempts a received typed filter.
	marker := ""
	return (&serverContext{profiles: &marker}).filterIn(answer)
}
