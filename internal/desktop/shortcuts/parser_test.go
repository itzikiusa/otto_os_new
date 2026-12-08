package shortcuts

import (
	"strings"
	"testing"
)

func TestPinnedMacParserAliasesAndFormat(t *testing.T) {
	for _, text := range []string{"Cmd+Ctrl+Shift+2", "CommandOrControl + Control + Shift + Digit2", "SUPER+CONTROL+SHIFT+2"} {
		h, err := Parse(text)
		if err != nil || h.Key != "Digit2" || h.Modifiers != Super|Control|Shift {
			t.Fatal(text, h, err)
		}
	}
	for _, tt := range []struct{ text, key string }{{"ALT+SPACE", "Space"}, {"NUMPLUS", "NumpadAdd"}, {"MediaTrackPrev", "MediaTrackPrevious"}, {"F24", "F24"}, {"Cmd+Cmd+Q", "KeyQ"}, {"Control++", ""}} {
		h, err := Parse(tt.text)
		if tt.key == "" {
			if err == nil || !strings.Contains(err.Error(), "Found empty token") {
				t.Fatal(tt.text, err)
			}
			continue
		}
		if err != nil || h.Key != tt.key {
			t.Fatal(tt.text, h, err)
		}
	}
	for _, text := range []string{"Ctrl+Q+Shift", "Shift+Alt", "", " A ", "Cmd+NotAKey"} {
		if _, err := Parse(text); err == nil {
			t.Fatal("accepted", text)
		}
	}
	_, err := Parse("Ctrl+Q+Shift")
	want := `Invalid hotkey format: "Ctrl+Q+Shift", an hotkey should have the modifiers first and only one main key, for example: "Shift + Alt + K"`
	if err == nil || err.Error() != want {
		t.Fatal(err)
	}
}
