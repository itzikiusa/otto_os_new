package workflows

import (
	"encoding/json"
	"otto/internal/core"
	"strings"
)

func CollectPRTargets(params, input json.RawMessage) []json.RawMessage {
	out := []json.RawMessage{}
	hasRef := func(v json.RawMessage) bool {
		m := bindingFields(v)
		for _, key := range []string{"repo_id", "worktree", "worktree_path"} {
			if value, ok := stringSpec(m, key); ok && strings.TrimSpace(value) != "" {
				return true
			}
		}
		return false
	}
	for _, v := range []json.RawMessage{params, input} {
		var entries []json.RawMessage
		_ = json.Unmarshal(bindingFields(v)["repos"], &entries)
		for _, entry := range entries {
			if hasRef(entry) {
				out = append(out, cloneRaw(entry))
			}
		}
	}
	if hasRef(input) {
		out = append(out, cloneRaw(input))
	}
	if object := objectValue(input); object != nil {
		object.Range(func(_ string, value any) bool {
			raw := encodeRaw(value)
			if objectValue(raw) != nil && hasRef(raw) {
				out = append(out, raw)
			}
			return true
		})
	}
	return out
}
func requireOpened(open bool, count uint64, prs []json.RawMessage) error {
	if open && count == 0 {
		messages := []string{}
		for _, pr := range prs {
			if e, ok := stringSpec(bindingFields(pr), "error"); ok {
				messages = append(messages, e)
			}
		}
		if len(messages) > 0 {
			return core.Error{Kind: core.Upstream, Detail: "git_pr: asked to open a PR but none opened — " + strings.Join(messages, "; ")}
		}
	}
	return nil
}
