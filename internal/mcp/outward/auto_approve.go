package outward

import (
	"fmt"
	"otto/internal/core"
	"strings"
)

// ValidateAutoApproveTarget checks catalog membership and the irreversible
// second toggle. Reversible per-tool rules always store that toggle off.
func ValidateAutoApproveTarget(kind, target string, allowIrreversible bool) (string, bool, error) {
	target = strings.TrimSpace(target)
	invalid := func(message string) (string, bool, error) {
		return "", false, core.Error{Kind: core.Invalid, Detail: message}
	}
	switch kind {
	case "tool":
		bare := strings.TrimPrefix(target, "otto.")
		if !ToolIsDangerous(bare) {
			if ToolCategory(bare) != nil {
				return invalid(fmt.Sprintf("'%s' is not a mutating tool — only mutating tools ask for approval", target))
			}
			return invalid(fmt.Sprintf("unknown otto tool '%s'", target))
		}
		if ToolIsIrreversible(bare) {
			if !allowIrreversible {
				return invalid(fmt.Sprintf("otto.%s is irreversible — auto-approving it needs the second explicit toggle (allow_irreversible: true)", bare))
			}
			return bare, true, nil
		}
		return bare, false, nil
	case "category":
		if allowIrreversible {
			return invalid("a category rule never covers irreversible tools — add a per-tool rule for one (allow_irreversible is only valid with target_kind 'tool')")
		}
		for _, category := range MutatingCategories() {
			if category.Category == target {
				return target, false, nil
			}
		}
		return invalid(fmt.Sprintf("unknown category '%s' (or it has no mutating tools)", target))
	default:
		return invalid(fmt.Sprintf("target_kind must be 'tool' or 'category', not '%s'", kind))
	}
}
