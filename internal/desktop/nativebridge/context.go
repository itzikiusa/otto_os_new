package nativebridge

import (
	"otto/internal/desktop/bridge"
	"strings"
)

// NativeContext is display/namespacing metadata, never command authority.
// Its values come from native registration rather than page JSON or URL query.
type NativeContext struct {
	APIOrigin string  `json:"apiOrigin,omitempty"`
	Label     string  `json:"label"`
	Owner     *string `json:"owner"`
}

func (h *Host) contextFor(target bridge.EventTarget) (NativeContext, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	view, ok := h.views[target.ViewID]
	if h.closed || !ok || view.target != target || !h.transport.TargetLive(target) {
		return NativeContext{}, bridge.ErrUnauthorized
	}
	context := NativeContext{Label: view.label, APIOrigin: h.apiOrigin}
	if strings.HasPrefix(view.label, "otto-pane-") {
		owner := strings.TrimPrefix(view.label, "otto-pane-")
		context.Owner = &owner
	}
	return context, nil
}
