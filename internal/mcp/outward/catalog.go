package outward

import (
	"fmt"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"slices"
	"strings"
)

// ToolSpecs returns owned values from the exact source-emitted static catalog.
// Category and mutability lookups retain a private immutable decoded snapshot.
func ToolSpecs() []map[string]any {
	value, err := orderedjson.Decode([]byte(sourceCatalogJSON))
	if err != nil {
		panic("invalid embedded source MCP catalog: " + err.Error())
	}
	rows := value.([]any)
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		object := row.(*orderedjson.Object)
		spec := make(map[string]any, object.Len())
		object.Range(func(key string, value any) bool { spec[key] = value; return true })
		out = append(out, spec)
	}
	return out
}

var catalogSpecs = ToolSpecs()

func ToolNames() []string {
	out := make([]string, 0, len(catalogSpecs))
	for _, spec := range catalogSpecs {
		if name, ok := spec["name"].(string); ok {
			out = append(out, name)
		}
	}
	return out
}

func ToolIsPersonOnly(bare string) bool    { return slices.Contains(personOnlyTools, bare) }
func ToolIsDangerous(bare string) bool     { return slices.Contains(dangerous, bare) }
func ToolIsIrreversible(bare string) bool  { return slices.Contains(irreversible, bare) }
func NativeSessionWriter(bare string) bool { return slices.Contains(nativeSessionWriters, bare) }
func ToolIsMutating(bare string) bool {
	if ToolIsDangerous(bare) {
		return true
	}
	if strings.HasPrefix(bare, "ui_") {
		for _, spec := range catalogSpecs {
			if spec["name"] == "otto."+bare {
				return spec["mutating"] == true
			}
		}
	}
	return false
}
func ToolCategory(bare string) *string {
	for _, spec := range catalogSpecs {
		if spec["name"] == "otto."+bare {
			if category, ok := spec["category"].(string); ok {
				return &category
			}
		}
	}
	return nil
}

type MutatingCategory struct {
	Category string   `json:"category"`
	Tools    []string `json:"tools"`
}

func MutatingCategories() []MutatingCategory {
	out := []MutatingCategory{}
	for _, spec := range catalogSpecs {
		name, ok := spec["name"].(string)
		if !ok {
			continue
		}
		bare := strings.TrimPrefix(name, "otto.")
		if !ToolIsDangerous(bare) {
			continue
		}
		category, ok := spec["category"].(string)
		if !ok {
			category = "Other"
		}
		found := false
		for i := range out {
			if out[i].Category == category {
				out[i].Tools = append(out[i].Tools, bare)
				found = true
				break
			}
		}
		if !found {
			out = append(out, MutatingCategory{Category: category, Tools: []string{bare}})
		}
	}
	return out
}
func MergeEnabled(stored *[]string, uiKnown, uiTools []string) []string {
	if stored == nil {
		return append(slices.Clone(defaultEnabled), uiTools...)
	}
	out := slices.Clone(*stored)
	if out == nil {
		out = []string{}
	}
	for _, tool := range uiTools {
		if !slices.Contains(uiKnown, tool) && !slices.Contains(out, tool) {
			out = append(out, tool)
		}
	}
	return out
}
func MCPToolEnabledForToken(internal, uiSession, outwardOn bool, enabled []string, short string) bool {
	return internal || ((outwardOn || uiSession) && slices.Contains(enabled, short))
}
func ApprovalGated(dangerous, exempt, tokenWriteGrant bool) bool {
	return dangerous && !exempt && !tokenWriteGrant
}
func NormalizeExemptTools(requested []string) ([]string, error) {
	out := []string{}
	for _, tool := range requested {
		bare := strings.TrimPrefix(strings.TrimSpace(tool), "otto.")
		if !ToolIsDangerous(bare) {
			message := fmt.Sprintf("unknown otto tool '%s'", tool)
			if ToolCategory(bare) != nil {
				message = fmt.Sprintf("'%s' is not a mutating tool — only mutating tools ask for approval", tool)
			}
			return nil, core.Error{Kind: core.Invalid, Detail: message}
		}
		if !slices.Contains(out, bare) {
			out = append(out, bare)
		}
	}
	return out, nil
}
func PruneExemptTools(exempt, enabled []string) []string {
	out := []string{}
	for _, tool := range exempt {
		if slices.Contains(enabled, tool) {
			out = append(out, tool)
		}
	}
	return out
}
