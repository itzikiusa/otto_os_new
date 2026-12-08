package product

import (
	"otto/internal/chronotime"
	"otto/internal/core"
	"strings"
)

// CheckAttachmentBaseUpdatedAt preserves source strict RFC3339 diagnostics and
// UTC instant identity; the shared relaxed Serde datetime parser is not used.
func CheckAttachmentBaseUpdatedAt(base *string, current chronotime.Time) error {
	if base == nil || strings.TrimSpace(*base) == "" {
		return nil
	}
	parsed, e := chronotime.ParseRFC3339Detailed(strings.TrimSpace(*base))
	if e != nil {
		return core.Error{Kind: core.Invalid, Detail: "base_updated_at is not RFC 3339: " + e.Error()}
	}
	if !parsed.Equal(current) {
		return core.Error{Kind: core.Conflict, Detail: "attachment changed since " + parsed.RFC3339() + " (now " + current.RFC3339() + "); reload before saving"}
	}
	return nil
}
