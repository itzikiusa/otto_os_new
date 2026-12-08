package bridge

import (
	"bytes"
	"encoding/json"
	"net/url"
	"strings"
)

// paneRouteOK combines popout::route_ok and panes::route_ok, preserving the
// source alphabet/byte limits and exclusion of guest/panel/snip routes.
func paneRouteOK(route string) bool {
	if route == "" || len(route) > 512 || strings.HasPrefix(route, "/") || strings.Contains(route, "..") || route == "s" || strings.HasPrefix(route, "s/") {
		return false
	}
	for _, c := range []byte(route) {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("/_-.~%:=&?+,@", rune(c))) {
			return false
		}
	}
	first := strings.SplitN(strings.SplitN(route, "/", 2)[0], "?", 2)[0]
	if strings.Contains(first, "%") {
		return false
	}
	switch first {
	case "bar", "tray", "room", "snip":
		return false
	}
	return true
}
func textField(value map[string]any, key string, maximum int) bool {
	s, ok := value[key].(string)
	return ok && len(s) <= maximum
}
func relayOK(raw json.RawMessage, guest bool) bool {
	var message map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&message); err != nil || message == nil || message["ns"] != "otto-side" {
		return false
	}
	// serde_json::to_vec measures compact UTF-8 JSON and does not escape HTML.
	var canonical bytes.Buffer
	encoder := json.NewEncoder(&canonical)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(message); err != nil || canonical.Len()-1 > 2097152 {
		return false
	}
	kind, ok := message["type"].(string)
	if !ok {
		return false
	}
	if guest && (kind == "ready" || kind == "route" || kind == "open-in-main") || !guest && kind == "navigate" {
		route, ok := message["route"].(string)
		return ok && paneRouteOK(route)
	}
	if guest && (kind == "close" || kind == "swap" || kind == "promote" || kind == "focus") {
		return true
	}
	if guest && kind == "key" {
		if !textField(message, "action", 64) {
			return false
		}
		index, exists := message["index"]
		if !exists {
			return true
		}
		number, ok := index.(json.Number)
		if !ok {
			return false
		}
		value, err := number.Int64()
		return err == nil && value >= 0 && value <= 10000
	}
	if kind == "workspace" || !guest && kind == "run-command" {
		return textField(message, "id", 256)
	}
	if !guest && kind == "host" {
		_, ok := message["padTraffic"].(bool)
		return textField(message, "primary", 256) && ok
	}
	if !guest && kind == "menu" {
		return textField(message, "id", 64)
	}
	if guest && kind == "commands" {
		list, ok := message["list"].([]any)
		if !ok || len(list) > 2000 {
			return false
		}
		for _, row := range list {
			command, ok := row.(map[string]any)
			if !ok || !textField(command, "id", 256) || !textField(command, "title", 256) {
				return false
			}
			for _, key := range []string{"group", "detail", "keywords", "shortcut"} {
				if _, exists := command[key]; exists && !textField(command, key, 512) {
					return false
				}
			}
		}
		return true
	}
	if guest && kind == "open-external" {
		raw, ok := message["url"].(string)
		if !ok || len(raw) > 2048 {
			return false
		}
		parsed, err := url.Parse(raw)
		return err == nil && parsed.IsAbs() && (parsed.Scheme == "http" || parsed.Scheme == "https")
	}
	return false
}
