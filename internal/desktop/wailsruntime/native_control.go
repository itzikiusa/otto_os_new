//go:build darwin && cgo

package wailsruntime

import (
	"encoding/json"
	"strings"

	"otto/internal/desktop/bridge"
)

// This private object is not a framework RPC subsystem or source SDK command.
// It carries only the selected runtime's implicit original window controls.
const nativeControlObject = -1

func nativeControlMessage(args bridge.FrameworkRuntimeArgs) (string, error) {
	if args.Object != nativeControlObject || args.Method != 0 {
		return "", bridge.ErrUnauthorized
	}
	var control struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(args.Args, &control); err != nil {
		return "", bridge.ErrUnauthorized
	}
	message := control.Message
	switch message {
	case "wails:runtime:ready", "wails:drag", "wails:drag:doubleclick",
		"wails:resize:n-resize", "wails:resize:ne-resize", "wails:resize:e-resize", "wails:resize:se-resize",
		"wails:resize:s-resize", "wails:resize:sw-resize", "wails:resize:w-resize", "wails:resize:nw-resize":
		return message, nil
	}
	const prefix = "wails:non-client-region:"
	if !strings.HasPrefix(message, prefix) {
		return "", bridge.ErrUnauthorized
	}
	// These are the tagged runtime's exact producer fields and original
	// framework normalizer's rectangle/kind requirements. Never forward an
	// arbitrary string to HandleMessage's other event/default branches.
	var payload struct {
		Version int `json:"version"`
		Regions []struct {
			Kind   string `json:"kind"`
			Left   int    `json:"left"`
			Top    int    `json:"top"`
			Right  int    `json:"right"`
			Bottom int    `json:"bottom"`
		} `json:"regions"`
	}
	if err := json.Unmarshal([]byte(strings.TrimPrefix(message, prefix)), &payload); err != nil || payload.Version != 1 || payload.Regions == nil {
		return "", bridge.ErrUnauthorized
	}
	for _, region := range payload.Regions {
		if region.Right <= region.Left || region.Bottom <= region.Top {
			return "", bridge.ErrUnauthorized
		}
		switch strings.ToLower(region.Kind) {
		case "caption", "minimize", "maximize", "close":
		default:
			return "", bridge.ErrUnauthorized
		}
	}
	return message, nil
}
