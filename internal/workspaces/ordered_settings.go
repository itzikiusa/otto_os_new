package workspaces

import (
	"context"
	"errors"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
)

// EditSettingsOrdered uses source preserve_order Value materialization while
// sharing the actual transaction/admission/error path of EditSettings. The old
// map API remains unchanged for callers that explicitly depend on Go maps.
func (r *Repo) EditSettingsOrdered(ctx context.Context, id string, edit func(*any) any) (any, error) {
	return r.editSettings(ctx, id, edit, decodeOrderedSettings, encodeOrderedSettings)
}
func decodeOrderedSettings(raw string) (any, error) {
	value, err := orderedjson.Decode([]byte(raw))
	if err != nil {
		message := err.Error()
		var syntax *serdejson.Error
		if errors.As(err, &syntax) {
			message = syntax.Plain()
		}
		return nil, core.Error{Kind: core.Internal, Detail: "bad json column: " + message}
	}
	return value, nil
}
func encodeOrderedSettings(value any) (string, error) {
	raw, err := orderedjson.Marshal(value)
	if err != nil {
		return "", core.Error{Kind: core.Internal, Detail: "bad json column: " + err.Error()}
	}
	return string(raw), nil
}
