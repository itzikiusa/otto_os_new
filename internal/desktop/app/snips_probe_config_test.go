//go:build otto_desktop_snips_probe

package app

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSnipProbeChecksActualNestedDesktopConfiguration(t *testing.T) {
	profile := t.TempDir()
	disabled := []byte(`{"shortcuts":{"snip":"","assistant":"","assistant.voice":""}}`)
	if err := os.WriteFile(filepath.Join(profile, "shortcuts.json"), disabled, 0600); err != nil {
		t.Fatal(err)
	}
	if err := validateSnipProbeShortcuts(profile); err == nil {
		t.Fatal("outer daemon data-dir file hid missing actual desktop configuration")
	}
	desktop := filepath.Join(profile, "desktop")
	if err := os.Mkdir(desktop, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(desktop, "shortcuts.json"), disabled, 0600); err != nil {
		t.Fatal(err)
	}
	if err := validateSnipProbeShortcuts(profile); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(desktop, "shortcuts.json"), []byte(`{"shortcuts":{"snip":"Cmd+Ctrl+Shift+2","assistant":"","assistant.voice":""}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := validateSnipProbeShortcuts(profile); err == nil {
		t.Fatal("active actual desktop chord accepted because outer file was disabled")
	}
}
