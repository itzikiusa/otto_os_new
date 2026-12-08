package uibridge

import (
	"encoding/json"
	"otto/internal/serdejson"
	"unicode"
)

type ClientFrame struct {
	Type         string   `json:"type"`
	ClientID     string   `json:"client_id"`
	WindowID     string   `json:"window_id"`
	Pane         Pane     `json:"pane"`
	HostWindowID *string  `json:"host_window_id"`
	Route        string   `json:"route"`
	Module       string   `json:"module"`
	Focused      bool     `json:"focused"`
	Visible      bool     `json:"visible"`
	Capabilities []string `json:"capabilities"`
}

var presenceFields = []serdejson.Field{{Name: "type", Kind: serdejson.String, Required: true}, {Name: "route", Kind: serdejson.String, Default: true}, {Name: "module", Kind: serdejson.String, Default: true}, {Name: "focused", Kind: serdejson.Bool, Default: true}, {Name: "visible", Kind: serdejson.Bool, Default: true}}
var helloFields = func() []serdejson.Field {
	v := append([]serdejson.Field(nil), presenceFields...)
	return append(v, serdejson.Field{Name: "client_id", Kind: serdejson.String, Required: true}, serdejson.Field{Name: "window_id", Kind: serdejson.String, Required: true}, serdejson.Field{Name: "pane", Kind: serdejson.Enum, Required: true, Variants: []string{"main", "side"}}, serdejson.Field{Name: "host_window_id", Kind: serdejson.String, Nullable: true, Default: true}, serdejson.Field{Name: "capabilities", Kind: serdejson.Array, Default: true, Element: &serdejson.Field{Kind: serdejson.String}})
}()

func shortOK(s string, max int) bool {
	if len(s) > max {
		return false
	}
	for _, c := range s {
		if unicode.IsControl(c) {
			return false
		}
	}
	return true
}
func ParseClientFrame(text string) *ClientFrame {
	if len(text) > MaxClientFrame {
		return nil
	}
	raw := []byte(text)
	tag, e := serdejson.Parse(raw, serdejson.Schema{Name: "ClientFrame", StrictUnknown: true, Fields: []serdejson.Field{{Name: "type", Kind: serdejson.String, Required: true}}})
	if e != nil {
		return nil
	}
	var kind string
	_ = json.Unmarshal(tag["type"], &kind)
	var fields []serdejson.Field
	switch kind {
	case "hello":
		fields = helloFields
	case "presence":
		fields = presenceFields
	default:
		return nil
	}
	known, e := serdejson.Parse(raw, serdejson.Schema{Name: "ClientFrame", Fields: fields, StrictUnknown: true})
	if e != nil {
		return nil
	}
	// Materialize only exact recognized fields; Go's case folding must not
	// reinterpret ignored Serde keys or override the validated enum tag.
	if pane, exists := known["pane"]; exists {
		value, e := serdejson.ParseEnum(pane, []string{"main", "side"})
		if e != nil {
			return nil
		}
		known["pane"], _ = json.Marshal(value)
	}
	canonical, marshalErr := json.Marshal(known)
	if marshalErr != nil {
		return nil
	}
	var frame ClientFrame
	if json.Unmarshal(canonical, &frame) != nil {
		return nil
	}
	if !shortOK(frame.Route, 2048) || !shortOK(frame.Module, 128) {
		return nil
	}
	if kind == "hello" {
		if frame.ClientID == "" || frame.WindowID == "" || !shortOK(frame.ClientID, 128) || !shortOK(frame.WindowID, 128) || frame.HostWindowID != nil && !shortOK(*frame.HostWindowID, 128) || len(frame.Capabilities) > 1024 {
			return nil
		}
		for _, c := range frame.Capabilities {
			if !shortOK(c, 128) {
				return nil
			}
		}
	}
	return &frame
}
