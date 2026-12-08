package browserlive

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

const (
	ModAlt   uint32 = 1
	ModCtrl  uint32 = 2
	ModMeta  uint32 = 4
	ModShift uint32 = 8
)

type InputCommand struct {
	Method string
	Params map[string]any
}

func finite(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}
func Mouse(action MouseAction, x, y float64, button MouseButton, buttons, clickCount uint32, deltaX, deltaY float64, modifiers uint32) InputCommand {
	kind := map[MouseAction]string{MouseMove: "mouseMoved", MouseDown: "mousePressed", MouseUp: "mouseReleased", MouseWheel: "mouseWheel"}[action]
	if button == "" {
		button = ButtonNone
	}
	p := map[string]any{"type": kind, "x": math.Max(0, finite(x)), "y": math.Max(0, finite(y)), "modifiers": modifiers & 15, "button": string(button), "buttons": buttons & 31}
	switch action {
	case MouseDown, MouseUp:
		p["clickCount"] = clampU32(clickCount, 1, 3)
	case MouseWheel:
		p["deltaX"] = math.Max(-10000, math.Min(10000, finite(deltaX)))
		p["deltaY"] = math.Max(-10000, math.Min(10000, finite(deltaY)))
	}
	return InputCommand{"Input.dispatchMouseEvent", p}
}
func VirtualKeyCode(code string) *uint32 {
	for _, pair := range []struct {
		prefix    string
		base      uint32
		low, high byte
	}{{"Key", 0, 'A', 'Z'}, {"Digit", 0, '0', '9'}, {"Numpad", 96 - '0', '0', '9'}} {
		if s, ok := strings.CutPrefix(code, pair.prefix); ok && len(s) == 1 && s[0] >= pair.low && s[0] <= pair.high {
			v := uint32(s[0]) + pair.base
			return &v
		}
	}
	if s, ok := strings.CutPrefix(code, "F"); ok {
		if n, e := strconv.ParseUint(strings.TrimPrefix(s, "+"), 10, 32); e == nil && n >= 1 && n <= 24 {
			v := uint32(111 + n)
			return &v
		}
	}
	v, ok := virtualKeys[code]
	if !ok {
		return nil
	}
	return &v
}

var virtualKeys = map[string]uint32{"Backspace": 8, "Tab": 9, "Enter": 13, "NumpadEnter": 13, "ShiftLeft": 16, "ShiftRight": 16, "ControlLeft": 17, "ControlRight": 17, "AltLeft": 18, "AltRight": 18, "Pause": 19, "CapsLock": 20, "Escape": 27, "Space": 32, "PageUp": 33, "PageDown": 34, "End": 35, "Home": 36, "ArrowLeft": 37, "ArrowUp": 38, "ArrowRight": 39, "ArrowDown": 40, "Insert": 45, "Delete": 46, "MetaLeft": 91, "OSLeft": 91, "MetaRight": 92, "OSRight": 92, "ContextMenu": 93, "NumpadMultiply": 106, "NumpadAdd": 107, "NumpadSubtract": 109, "NumpadDecimal": 110, "NumpadDivide": 111, "Semicolon": 186, "Equal": 187, "Comma": 188, "Minus": 189, "Period": 190, "Slash": 191, "Backquote": 192, "BracketLeft": 219, "Backslash": 220, "BracketRight": 221, "Quote": 222}

func EditingCommand(code string, modifiers uint32) *string {
	if modifiers&(ModMeta|ModCtrl) == 0 || modifiers&ModAlt != 0 {
		return nil
	}
	shift := modifiers&ModShift != 0
	v := ""
	switch {
	case code == "KeyA" && !shift:
		v = "selectAll"
	case code == "KeyC" && !shift:
		v = "copy"
	case code == "KeyX" && !shift:
		v = "cut"
	case code == "KeyV" && !shift:
		v = "paste"
	case code == "KeyZ" && !shift:
		v = "undo"
	case code == "KeyZ" && shift || code == "KeyY" && !shift:
		v = "redo"
	}
	if v == "" {
		return nil
	}
	return &v
}
func capChars(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		r = r[:n]
	}
	return string(r)
}
func Key(action KeyAction, key, code string, text *string, keyCode *uint32, location uint32, repeat bool, modifiers uint32) InputCommand {
	modifiers &= 15
	vk := uint32(0)
	if keyCode == nil {
		keyCode = VirtualKeyCode(code)
	}
	if keyCode != nil {
		vk = *keyCode
	}
	var t *string
	if text != nil && (*text == "\n" || *text == "\r\n") {
		s := "\r"
		t = &s
	} else if text != nil && *text != "" {
		s := capChars(*text, 16)
		t = &s
	} else if code == "Enter" || code == "NumpadEnter" {
		s := "\r"
		t = &s
	}
	p := map[string]any{"modifiers": modifiers, "key": capChars(key, 32), "code": capChars(code, 32), "windowsVirtualKeyCode": vk, "nativeVirtualKeyCode": vk, "autoRepeat": repeat, "location": min(location, uint32(3))}
	if action == KeyUp {
		p["type"] = "keyUp"
	} else if t != nil && modifiers&(ModCtrl|ModMeta) == 0 {
		p["type"] = "keyDown"
		p["text"] = *t
		p["unmodifiedText"] = *t
	} else {
		p["type"] = "rawKeyDown"
		if cmd := EditingCommand(code, modifiers); cmd != nil {
			p["commands"] = []string{*cmd}
		}
	}
	return InputCommand{"Input.dispatchKeyEvent", p}
}
func InsertText(text string) InputCommand {
	return InputCommand{"Input.insertText", map[string]any{"text": capChars(text, MaxPasteChars)}}
}
func IMEComposition(text string, start, end int64) InputCommand {
	text = capChars(text, 1024)
	n := int64(len([]rune(text)))
	return InputCommand{"Input.imeSetComposition", map[string]any{"text": text, "selectionStart": max(int64(0), min(n, start)), "selectionEnd": max(int64(0), min(n, end))}}
}
func NormalizeCursor(css string) string {
	v := strings.TrimSpace(css[strings.LastIndex(css, ",")+1:])
	switch v {
	case "pointer", "grab", "grabbing", "wait", "progress", "crosshair", "help", "col-resize", "row-resize", "zoom-in", "zoom-out", "copy", "context-menu", "cell", "none":
		return v
	case "text", "vertical-text":
		return "text"
	case "move", "all-scroll":
		return "move"
	case "not-allowed", "no-drop":
		return "not-allowed"
	case "ew-resize", "e-resize", "w-resize":
		return "ew-resize"
	case "ns-resize", "n-resize", "s-resize":
		return "ns-resize"
	case "nesw-resize", "ne-resize", "sw-resize":
		return "nesw-resize"
	case "nwse-resize", "nw-resize", "se-resize":
		return "nwse-resize"
	}
	return "default"
}
func CursorProbeExpr(x, y float64) string {
	return fmt.Sprintf("(function(){var e=document.elementFromPoint(%s,%s);if(!e)return 'default';var c=getComputedStyle(e).cursor;if(c&&c!=='auto')return c;if(e.closest('a[href],button,[role=button],label,select,summary'))return 'pointer';if(e.isContentEditable||e.closest('input:not([type=button]):not([type=submit]):not([type=checkbox]):not([type=radio]),textarea'))return 'text';return 'default';})()", strconv.FormatFloat(finite(x), 'f', -1, 64), strconv.FormatFloat(finite(y), 'f', -1, 64))
}
