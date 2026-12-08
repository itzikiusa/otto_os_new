package bridge

import (
	"encoding/json"
	"testing"
)

// Tauri InvokeBody captures any JSON Value; source tray_info(AppHandle) has no JS args.
func TestIndependentSourceNoArgumentCommandsIgnoreValidBodyShapes(t *testing.T) {
	for _, body := range []string{`[]`, `1`, `true`, `"text"`} {
		var target NoArgs
		if e := decodeRequired(json.RawMessage(body), &target); e != nil {
			t.Errorf("source zero-JS-arg command rejects valid Value %s: %v", body, e)
		}
	}
}
