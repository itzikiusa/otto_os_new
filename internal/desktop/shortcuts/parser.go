// Accelerator grammar and aliases follow the pinned global-hotkey 0.8.0
// hotkey.rs parser (Tauri contributors, MIT OR Apache-2.0).
package shortcuts

import (
	"fmt"
	"strings"
)

type Modifiers uint8

const (
	Shift Modifiers = 1 << iota
	Control
	Alt
	Super
)

type HotKey struct {
	Modifiers Modifiers
	Key       string
}

func Parse(text string) (HotKey, error) {
	h := HotKey{}
	tokens := strings.Split(text, "+")
	invalid := func() error {
		return fmt.Errorf("Invalid hotkey format: \"%s\", an hotkey should have the modifiers first and only one main key, for example: \"Shift + Alt + K\"", text)
	}
	parseKey := func(token string) (string, error) {
		if key, ok := keyAliases[strings.ToUpper(token)]; ok {
			return key, nil
		}
		return "", fmt.Errorf("Couldn't recognize \"%s\" as a valid key for hotkey, if you feel like it should be, please report this to https://github.com/tauri-apps/muda", token)
	}
	if len(tokens) == 1 {
		key, err := parseKey(tokens[0])
		h.Key = key
		return h, err
	}
	for _, raw := range tokens {
		token := strings.TrimSpace(raw)
		if token == "" {
			return h, fmt.Errorf("Found empty token while parsing hotkey: %s", text)
		}
		if h.Key != "" {
			return h, invalid()
		}
		switch strings.ToUpper(token) {
		case "OPTION", "ALT":
			h.Modifiers |= Alt
		case "CONTROL", "CTRL":
			h.Modifiers |= Control
		case "COMMAND", "CMD", "SUPER", "COMMANDORCONTROL", "COMMANDORCTRL", "CMDORCTRL", "CMDORCONTROL":
			h.Modifiers |= Super
		case "SHIFT":
			h.Modifiers |= Shift
		default:
			key, err := parseKey(token)
			if err != nil {
				return h, err
			}
			h.Key = key
		}
	}
	if h.Key == "" {
		return h, invalid()
	}
	return h, nil
}

var keyAliases = map[string]string{
	"BACKQUOTE":          "Backquote",
	"`":                  "Backquote",
	"BACKSLASH":          "Backslash",
	"\\":                 "Backslash",
	"BRACKETLEFT":        "BracketLeft",
	"[":                  "BracketLeft",
	"BRACKETRIGHT":       "BracketRight",
	"]":                  "BracketRight",
	"PAUSE":              "Pause",
	"PAUSEBREAK":         "Pause",
	"COMMA":              "Comma",
	",":                  "Comma",
	"DIGIT0":             "Digit0",
	"0":                  "Digit0",
	"DIGIT1":             "Digit1",
	"1":                  "Digit1",
	"DIGIT2":             "Digit2",
	"2":                  "Digit2",
	"DIGIT3":             "Digit3",
	"3":                  "Digit3",
	"DIGIT4":             "Digit4",
	"4":                  "Digit4",
	"DIGIT5":             "Digit5",
	"5":                  "Digit5",
	"DIGIT6":             "Digit6",
	"6":                  "Digit6",
	"DIGIT7":             "Digit7",
	"7":                  "Digit7",
	"DIGIT8":             "Digit8",
	"8":                  "Digit8",
	"DIGIT9":             "Digit9",
	"9":                  "Digit9",
	"EQUAL":              "Equal",
	"=":                  "Equal",
	"KEYA":               "KeyA",
	"A":                  "KeyA",
	"KEYB":               "KeyB",
	"B":                  "KeyB",
	"KEYC":               "KeyC",
	"C":                  "KeyC",
	"KEYD":               "KeyD",
	"D":                  "KeyD",
	"KEYE":               "KeyE",
	"E":                  "KeyE",
	"KEYF":               "KeyF",
	"F":                  "KeyF",
	"KEYG":               "KeyG",
	"G":                  "KeyG",
	"KEYH":               "KeyH",
	"H":                  "KeyH",
	"KEYI":               "KeyI",
	"I":                  "KeyI",
	"KEYJ":               "KeyJ",
	"J":                  "KeyJ",
	"KEYK":               "KeyK",
	"K":                  "KeyK",
	"KEYL":               "KeyL",
	"L":                  "KeyL",
	"KEYM":               "KeyM",
	"M":                  "KeyM",
	"KEYN":               "KeyN",
	"N":                  "KeyN",
	"KEYO":               "KeyO",
	"O":                  "KeyO",
	"KEYP":               "KeyP",
	"P":                  "KeyP",
	"KEYQ":               "KeyQ",
	"Q":                  "KeyQ",
	"KEYR":               "KeyR",
	"R":                  "KeyR",
	"KEYS":               "KeyS",
	"S":                  "KeyS",
	"KEYT":               "KeyT",
	"T":                  "KeyT",
	"KEYU":               "KeyU",
	"U":                  "KeyU",
	"KEYV":               "KeyV",
	"V":                  "KeyV",
	"KEYW":               "KeyW",
	"W":                  "KeyW",
	"KEYX":               "KeyX",
	"X":                  "KeyX",
	"KEYY":               "KeyY",
	"Y":                  "KeyY",
	"KEYZ":               "KeyZ",
	"Z":                  "KeyZ",
	"MINUS":              "Minus",
	"-":                  "Minus",
	"PERIOD":             "Period",
	".":                  "Period",
	"QUOTE":              "Quote",
	"'":                  "Quote",
	"SEMICOLON":          "Semicolon",
	";":                  "Semicolon",
	"SLASH":              "Slash",
	"/":                  "Slash",
	"BACKSPACE":          "Backspace",
	"CAPSLOCK":           "CapsLock",
	"ENTER":              "Enter",
	"SPACE":              "Space",
	"TAB":                "Tab",
	"DELETE":             "Delete",
	"END":                "End",
	"HOME":               "Home",
	"INSERT":             "Insert",
	"PAGEDOWN":           "PageDown",
	"PAGEUP":             "PageUp",
	"PRINTSCREEN":        "PrintScreen",
	"SCROLLLOCK":         "ScrollLock",
	"ARROWDOWN":          "ArrowDown",
	"DOWN":               "ArrowDown",
	"ARROWLEFT":          "ArrowLeft",
	"LEFT":               "ArrowLeft",
	"ARROWRIGHT":         "ArrowRight",
	"RIGHT":              "ArrowRight",
	"ARROWUP":            "ArrowUp",
	"UP":                 "ArrowUp",
	"NUMLOCK":            "NumLock",
	"NUMPAD0":            "Numpad0",
	"NUM0":               "Numpad0",
	"NUMPAD1":            "Numpad1",
	"NUM1":               "Numpad1",
	"NUMPAD2":            "Numpad2",
	"NUM2":               "Numpad2",
	"NUMPAD3":            "Numpad3",
	"NUM3":               "Numpad3",
	"NUMPAD4":            "Numpad4",
	"NUM4":               "Numpad4",
	"NUMPAD5":            "Numpad5",
	"NUM5":               "Numpad5",
	"NUMPAD6":            "Numpad6",
	"NUM6":               "Numpad6",
	"NUMPAD7":            "Numpad7",
	"NUM7":               "Numpad7",
	"NUMPAD8":            "Numpad8",
	"NUM8":               "Numpad8",
	"NUMPAD9":            "Numpad9",
	"NUM9":               "Numpad9",
	"NUMPADADD":          "NumpadAdd",
	"NUMADD":             "NumpadAdd",
	"NUMPADPLUS":         "NumpadAdd",
	"NUMPLUS":            "NumpadAdd",
	"NUMPADDECIMAL":      "NumpadDecimal",
	"NUMDECIMAL":         "NumpadDecimal",
	"NUMPADDIVIDE":       "NumpadDivide",
	"NUMDIVIDE":          "NumpadDivide",
	"NUMPADENTER":        "NumpadEnter",
	"NUMENTER":           "NumpadEnter",
	"NUMPADEQUAL":        "NumpadEqual",
	"NUMEQUAL":           "NumpadEqual",
	"NUMPADMULTIPLY":     "NumpadMultiply",
	"NUMMULTIPLY":        "NumpadMultiply",
	"NUMPADSUBTRACT":     "NumpadSubtract",
	"NUMSUBTRACT":        "NumpadSubtract",
	"ESCAPE":             "Escape",
	"ESC":                "Escape",
	"F1":                 "F1",
	"F2":                 "F2",
	"F3":                 "F3",
	"F4":                 "F4",
	"F5":                 "F5",
	"F6":                 "F6",
	"F7":                 "F7",
	"F8":                 "F8",
	"F9":                 "F9",
	"F10":                "F10",
	"F11":                "F11",
	"F12":                "F12",
	"AUDIOVOLUMEDOWN":    "AudioVolumeDown",
	"VOLUMEDOWN":         "AudioVolumeDown",
	"AUDIOVOLUMEUP":      "AudioVolumeUp",
	"VOLUMEUP":           "AudioVolumeUp",
	"AUDIOVOLUMEMUTE":    "AudioVolumeMute",
	"VOLUMEMUTE":         "AudioVolumeMute",
	"MEDIAPLAY":          "MediaPlay",
	"MEDIAPAUSE":         "MediaPause",
	"MEDIAPLAYPAUSE":     "MediaPlayPause",
	"MEDIASTOP":          "MediaStop",
	"MEDIATRACKNEXT":     "MediaTrackNext",
	"MEDIATRACKPREV":     "MediaTrackPrevious",
	"MEDIATRACKPREVIOUS": "MediaTrackPrevious",
	"F13":                "F13",
	"F14":                "F14",
	"F15":                "F15",
	"F16":                "F16",
	"F17":                "F17",
	"F18":                "F18",
	"F19":                "F19",
	"F20":                "F20",
	"F21":                "F21",
	"F22":                "F22",
	"F23":                "F23",
	"F24":                "F24",
}
