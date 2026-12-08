package githttp

import (
	"encoding/json"
	"otto/internal/core"
)

func newID() string                          { return core.NewID() }
func invalid(detail string) error            { return core.Error{Kind: core.Invalid, Detail: detail} }
func decodeJSON(raw []byte, value any) error { return json.Unmarshal(raw, value) }
