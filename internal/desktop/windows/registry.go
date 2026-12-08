// Package windows owns the persisted native host window set. Geometry is in
// physical pixels, matching the source registry rather than AppKit points.
package windows

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"otto/internal/serdejson"
	"path/filepath"
	"strings"
)

type Frame struct {
	Label      string `json:"label"`
	X          int32  `json:"x"`
	Y          int32  `json:"y"`
	W          uint32 `json:"w"`
	H          uint32 `json:"h"`
	Fullscreen bool   `json:"fullscreen"`
}
type Registry struct {
	NextID  uint32  `json:"next_id"`
	Windows []Frame `json:"windows"`
}
type Monitor struct {
	X, Y int32
	W, H uint32
}

func number32(signed bool) func(json.RawMessage) error {
	return func(raw json.RawMessage) error {
		if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return errors.New("null is not a physical frame integer")
		}
		if signed {
			var value int32
			return json.Unmarshal(raw, &value)
		}
		var value uint32
		return json.Unmarshal(raw, &value)
	}
}

var frameSchema = serdejson.Schema{Name: "WinFrame", Fields: []serdejson.Field{
	{Name: "label", Kind: serdejson.String, Required: true},
	{Name: "x", Kind: serdejson.Value, Required: true, Validate: number32(true)},
	{Name: "y", Kind: serdejson.Value, Required: true, Validate: number32(true)},
	{Name: "w", Kind: serdejson.Value, Required: true, Validate: number32(false)},
	{Name: "h", Kind: serdejson.Value, Required: true, Validate: number32(false)},
	{Name: "fullscreen", Kind: serdejson.Bool, Default: true},
}}
var registrySchema = serdejson.Schema{Name: "Registry", Fields: []serdejson.Field{
	{Name: "next_id", Kind: serdejson.Value, Required: true, Validate: number32(false)},
	{Name: "windows", Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &frameSchema}, Required: true},
}}

// Missing/unreadable/malformed state degrades to a source-compatible first
// launch. Shared Serde parsing also preserves required/default fields, duplicate
// rejection, positional structs and ignored unknown-field Unicode behavior.
func Load(path string) Registry {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Registry{}
	}
	object, failure := serdejson.Parse(raw, registrySchema)
	if failure != nil {
		return Registry{}
	}
	result := Registry{}
	if json.Unmarshal(object["next_id"], &result.NextID) != nil {
		return Registry{}
	}
	var frames []json.RawMessage
	if json.Unmarshal(object["windows"], &frames) != nil {
		return Registry{}
	}
	result.Windows = make([]Frame, 0, len(frames))
	for _, rawFrame := range frames {
		fields, failure := serdejson.Parse(rawFrame, frameSchema)
		if failure != nil {
			return Registry{}
		}
		var frame Frame
		targets := map[string]any{"label": &frame.Label, "x": &frame.X, "y": &frame.Y, "w": &frame.W, "h": &frame.H, "fullscreen": &frame.Fullscreen}
		for field, target := range targets {
			value, present := fields[field]
			if present && json.Unmarshal(value, target) != nil {
				return Registry{}
			}
		}
		result.Windows = append(result.Windows, frame)
	}
	return result
}
func Save(path string, registry Registry) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	if registry.Windows == nil {
		registry.Windows = []Frame{}
	}
	raw, err := json.MarshalIndent(registry, "", "  ")
	if err != nil {
		return err
	}
	temporary := path + ".tmp"
	if err = os.WriteFile(temporary, raw, 0600); err != nil {
		return err
	}
	return os.Rename(temporary, path)
}
func IsApp(label string) bool {
	return !strings.HasPrefix(label, "otto-browser-") && !strings.HasPrefix(label, "otto-pane-") && !strings.HasPrefix(label, "room-") && !strings.HasPrefix(label, "host-room-") && label != "otto-bar" && label != "otto-tray"
}
func IsRegistry(label string) bool { return IsApp(label) && !strings.HasPrefix(label, "popout-") }
func KeepsAlive(label string) bool { return IsApp(label) || strings.HasPrefix(label, "host-room-") }
func Clamp(frame *Frame, monitors []Monitor) {
	if len(monitors) == 0 {
		return
	}
	for _, m := range monitors {
		if int64(frame.X)+int64(frame.W) > int64(m.X)+40 && int64(frame.X) < int64(m.X)+int64(m.W)-40 && int64(frame.Y) >= int64(m.Y)-20 && int64(frame.Y) < int64(m.Y)+int64(m.H)-40 {
			return
		}
	}
	first := monitors[0]
	frame.X = first.X + int32(saturatingSub(first.W, frame.W)/2)
	frame.Y = first.Y + int32(saturatingSub(first.H, frame.H)/2)
}
func saturatingSub(a, b uint32) uint32 {
	if a < b {
		return 0
	}
	return a - b
}
func overlap(a int32, alen uint32, b int32, blen uint32) int64 {
	return max(0, min(int64(a)+int64(alen), int64(b)+int64(blen))-max(int64(a), int64(b)))
}
func Fit(frame *Frame, monitors []Monitor) {
	if len(monitors) == 0 {
		return
	}
	selected := monitors[0]
	score := int64(-1)
	// Iterator::max_by_key selects the last monitor on an equal overlap.
	for _, m := range monitors {
		candidate := overlap(frame.X, frame.W, m.X, m.W) * overlap(frame.Y, frame.H, m.Y, m.H)
		if candidate >= score {
			score = candidate
			selected = m
		}
	}
	frame.W = min(frame.W, selected.W)
	frame.H = min(frame.H, selected.H)
	frame.X = int32(max(int64(selected.X), min(int64(frame.X), int64(selected.X)+int64(selected.W)-int64(frame.W))))
	frame.Y = int32(max(int64(selected.Y), min(int64(frame.Y), int64(selected.Y)+int64(selected.H)-int64(frame.H))))
}
