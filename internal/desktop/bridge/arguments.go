package bridge

import (
	"encoding/json"
	"net/url"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"strings"
)

// Tauri extracts arguments from an already materialized serde_json::Value.
// Nested structs therefore accept both maps and ordered positional sequences;
// only Bounds denies unknown map keys. Keep this boundary separate from the
// keyed top-level command arguments and opaque message Values.
var nativeBoundsSchema = serdejson.Schema{Name: "Bounds", DenyUnknown: true, Fields: []serdejson.Field{
	{Name: "x", Kind: serdejson.Float64, Required: true},
	{Name: "y", Kind: serdejson.Float64, Required: true},
	{Name: "width", Kind: serdejson.Float64, Required: true},
	{Name: "height", Kind: serdejson.Float64, Required: true},
}}
var nativeRoomCredentialSchema = serdejson.Schema{Name: "RoomCredential", Fields: []serdejson.Field{
	{Name: "room_id", Kind: serdejson.String, Required: true},
	{Name: "member_id", Kind: serdejson.String, Required: true},
	{Name: "token", Kind: serdejson.String, Required: true},
}}

func nativeStructValue(raw []byte, schema serdejson.Schema, target any) error {
	value, err := orderedjson.Decode(raw)
	if err != nil {
		return err
	}
	fields, failure := serdejson.ParseContentValue(value, schema)
	if failure != nil {
		return failure
	}
	normalized, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	return json.Unmarshal(normalized, target)
}
func (b *Bounds) UnmarshalJSON(raw []byte) error {
	type wire Bounds
	var value wire
	if err := nativeStructValue(raw, nativeBoundsSchema, &value); err != nil {
		return err
	}
	*b = Bounds(value)
	return nil
}
func (m *PaneMode) UnmarshalJSON(raw []byte) error {
	value, err := orderedjson.Decode(raw)
	if err != nil {
		return err
	}
	// serde_json::Value's enum visitor requires a single-key object before
	// selecting a variant; duplicate keys have already collapsed in Value.
	if object, ok := value.(*orderedjson.Object); ok && object.Len() != 1 {
		return &serdejson.Error{Category: serdejson.Data, Message: "invalid value: map, expected map with a single key"}
	}
	_, failure := serdejson.ParseContentValue(map[string]any{"mode": value}, serdejson.Schema{Name: "ModeArgument", Fields: []serdejson.Field{{Name: "mode", Kind: serdejson.Enum, Required: true, Variants: []string{"attached", "side", "primary"}}}})
	if failure != nil {
		return failure
	}
	switch v := value.(type) {
	case string:
		*m = PaneMode(v)
	case *orderedjson.Object:
		v.Range(func(name string, _ any) bool { *m = PaneMode(name); return false })
	}
	return nil
}
func (c *RoomCredential) UnmarshalJSON(raw []byte) error {
	type wire RoomCredential
	var value wire
	if err := nativeStructValue(raw, nativeRoomCredentialSchema, &value); err != nil {
		return err
	}
	*c = RoomCredential(value)
	return nil
}

// localPaneDocument mirrors panes_policy::local_document after replacing the
// Tauri asset origin with the explicitly registered Wails/native asset origin.
func localPaneDocument(c Caller) bool {
	parsed, err := url.Parse(c.URL())
	if err != nil || parsed.User != nil || parsed.Port() != "" || (parsed.Path != "" && parsed.Path != "/" && parsed.Path != "/index.html") {
		return false
	}
	route := strings.TrimLeft(parsed.EscapedFragment(), "/")
	first := strings.SplitN(strings.SplitN(route, "/", 2)[0], "?", 2)[0]
	if strings.Contains(first, "%") {
		return false
	}
	switch first {
	case "room", "s", "bar", "tray":
		return false
	}
	return true
}
