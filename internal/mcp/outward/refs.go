package outward

import (
	"encoding/json"
	"fmt"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/mcp/valuejson"
	"otto/internal/orderedjson"
	"slices"
	"strconv"
	"strings"
)

func IsUITool(tool string) bool {
	for _, spec := range catalogSpecs {
		if spec["name"] == "otto."+tool && spec["category"] == "UI control" {
			return true
		}
	}
	return false
}
func PinGlobal(tool string) bool {
	if IsUITool(tool) || strings.HasPrefix(tool, "aws_") || strings.HasPrefix(tool, "k8s_") || slices.Contains(pinGlobalTools, tool) {
		return true
	}
	for _, entry := range directoryTools {
		if entry.Tool == tool {
			return true
		}
	}
	return false
}
func PinVerdict(scope auth.MCPScope, tool string, args any) *string {
	workspace, ok := objectValue(args, "workspace_id").(string)
	var ws *string
	if ok && workspace != "" {
		ws = &workspace
	}
	if reason := scope.DenyReason(tool, ToolIsMutating(tool), ws); reason != nil {
		out := "token scope: " + *reason
		return &out
	}
	if scope.WorkspaceID == nil || *scope.WorkspaceID == "" {
		return nil
	}
	pin := *scope.WorkspaceID
	if slices.Contains(pinUnverifiable, tool) {
		out := fmt.Sprintf("token scope: this token is scoped to workspace '%s', and '%s' addresses an object whose workspace Otto cannot verify — use a token without a workspace pin for it", pin, tool)
		return &out
	}
	if ws == nil && !PinGlobal(tool) {
		out := fmt.Sprintf("token scope: this token is scoped to workspace '%s', and Otto cannot establish which workspace this '%s' call touches — use a token without a workspace pin for it", pin, tool)
		return &out
	}
	return nil
}
func I64Lenient(value any) *int64 {
	var number int64
	switch v := value.(type) {
	case string:
		n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		if err != nil {
			return nil
		}
		number = n
	case json.Number:
		n, err := strconv.ParseInt(string(v), 10, 64)
		if err != nil {
			return nil
		}
		number = n
	case int64:
		number = v
	case int:
		number = int64(v)
	case uint64:
		if v > uint64(1<<63-1) {
			return nil
		}
		number = int64(v)
	default:
		return nil
	}
	return &number
}
func NormalizeArgs(tool string, args any) map[string]any {
	want, alias := "", ""
	switch tool {
	case "get_pr", "comment_pr", "get_pr_checks", "get_pr_diff", "merge_pr":
		want, alias = "number", "pr_number"
	case "start_pr_review", "list_pr_reviews":
		want, alias = "pr_number", "number"
	default:
		return nil
	}
	object, ok := args.(map[string]any)
	if !ok {
		return nil
	}
	value, found := object[want]
	if !found {
		value, found = object[alias]
	}
	if !found {
		return nil
	}
	number := I64Lenient(value)
	if number == nil {
		return nil
	}
	_, hasAlias := object[alias]
	if current, present := object[want]; present && !hasAlias {
		switch current.(type) {
		case json.Number, int64, int, uint64:
			if n := I64Lenient(current); n != nil && *n == *number {
				return nil
			}
		}
	}
	// JSON Value is an owned tree in source, so changed arguments own nested data.
	out := cloneValue(object).(map[string]any)
	delete(out, alias)
	out[want] = json.Number(strconv.FormatInt(*number, 10))
	return out
}
func ConfluencePageID(reference string) *string {
	text := strings.TrimSpace(reference)
	digits := func(value string) string {
		end := 0
		for end < len(value) && value[end] >= '0' && value[end] <= '9' {
			end++
		}
		return value[:end]
	}
	if text != "" && digits(text) == text {
		return &text
	}
	for _, marker := range []string{"pageId=", "/pages/"} {
		if index := strings.Index(text, marker); index >= 0 {
			value := digits(text[index+len(marker):])
			if value != "" {
				return &value
			}
		}
	}
	return nil
}
func asciiEqual(a, b string) bool {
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
func MatchTransition(list any, wanted string) (string, error) {
	rows, _ := list.([]any)
	field := func(row any, key string) string {
		text, _ := objectValue(row, key).(string)
		return text
	}
	idOf := func(row any) string {
		if text, ok := objectValue(row, "id").(string); ok {
			return text
		}
		switch objectValue(row, "id").(type) {
		case json.Number, int64, int, uint64, float64:
			raw, err := valuejson.Marshal(objectValue(row, "id"))
			if err == nil {
				return string(raw)
			}
		}
		return ""
	}
	listing := func() string {
		lines := make([]string, 0, len(rows))
		for _, row := range rows {
			lines = append(lines, "- "+idOf(row)+"  "+field(row, "name")+" → "+field(row, "to_status"))
		}
		return strings.Join(lines, "\n")
	}
	for _, key := range []string{"name", "to_status"} {
		hits := []any{}
		for _, row := range rows {
			if asciiEqual(field(row, key), strings.TrimSpace(wanted)) {
				hits = append(hits, row)
			}
		}
		if len(hits) == 1 {
			return idOf(hits[0]), nil
		}
		if len(hits) > 1 {
			return "", core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("transition '%s' matches %d transitions — pass one id as transition_id:\n%s", wanted, len(hits), listing())}
		}
	}
	return "", core.Error{Kind: core.NotFound, Detail: fmt.Sprintf("no transition named '%s' is available for this issue. Available:\n%s", wanted, listing())}
}

type WorkspaceMembership struct {
	ID   string
	Role auth.Role
}

func PickVaultWorkspace(rows []WorkspaceMembership, mutating bool) *string {
	for _, row := range rows {
		if !mutating || row.Role == auth.Editor || row.Role == auth.Admin {
			id := row.ID
			return &id
		}
	}
	if len(rows) > 0 {
		id := rows[0].ID
		return &id
	}
	return nil
}

// NormalizeValueArgs retains owned ordered objects for real raw-Value ingress.
// NormalizeArgs remains the compatible map-only helper for existing Go callers.
func NormalizeValueArgs(tool string, args any) any {
	object, ok := args.(*orderedjson.Object)
	if !ok {
		if result := NormalizeArgs(tool, args); result != nil {
			return result
		}
		return nil
	}
	want, alias := "", ""
	switch tool {
	case "get_pr", "comment_pr", "get_pr_checks", "get_pr_diff", "merge_pr":
		want, alias = "number", "pr_number"
	case "start_pr_review", "list_pr_reviews":
		want, alias = "pr_number", "number"
	default:
		return nil
	}
	value, found := object.Get(want)
	if !found {
		value, found = object.Get(alias)
	}
	if !found {
		return nil
	}
	number := I64Lenient(value)
	if number == nil {
		return nil
	}
	_, hasAlias := object.Get(alias)
	if current, present := object.Get(want); present && !hasAlias {
		switch current.(type) {
		case json.Number, int64, int, uint64:
			if n := I64Lenient(current); n != nil && *n == *number {
				return nil
			}
		}
	}
	out := orderedjson.Clone(object).(*orderedjson.Object)
	out.Remove(alias)
	out.Set(want, json.Number(strconv.FormatInt(*number, 10)))
	return out
}
