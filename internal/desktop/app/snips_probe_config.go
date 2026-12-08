//go:build otto_desktop_snips_probe

package app

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
)

// cmd/desktop passes dataDir/desktop as app.StateDir; the real shell registry
// reads that directory. An outer daemon-root file cannot disable its chords.
func validateSnipProbeShortcuts(dataDir string) error {
	raw, err := os.ReadFile(filepath.Join(dataDir, "desktop", "shortcuts.json"))
	expected := []byte(`{"shortcuts":{"snip":"","assistant":"","assistant.voice":""}}`)
	if err != nil || !bytes.Equal(bytes.TrimSpace(raw), expected) {
		return errors.New("Snip application probe requires exact private data-dir/desktop/shortcuts.json with all shortcuts disabled before native startup")
	}
	return nil
}
