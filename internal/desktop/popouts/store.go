package popouts

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"

	"otto/internal/desktop/windows"
	"otto/internal/serdejson"
)

type store struct {
	Frames map[string]windows.Frame `json:"frames"`
	Order  []string                 `json:"order"`
}

func emptyStore() store { return store{Frames: map[string]windows.Frame{}, Order: []string{}} }
func frameInteger(signed bool) func(json.RawMessage) error {
	return func(raw json.RawMessage) error {
		if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return errors.New("null frame integer")
		}
		if signed {
			var value int32
			return json.Unmarshal(raw, &value)
		}
		var value uint32
		return json.Unmarshal(raw, &value)
	}
}

// WinFrame is the same source structure used by windows.json. Parsing retains
// source positional/default/duplicate behavior, including ignored future values.
var rememberedFrameSchema = serdejson.Schema{Name: "WinFrame", Fields: []serdejson.Field{
	{Name: "label", Kind: serdejson.String, Required: true}, {Name: "x", Kind: serdejson.Value, Required: true, Validate: frameInteger(true)}, {Name: "y", Kind: serdejson.Value, Required: true, Validate: frameInteger(true)}, {Name: "w", Kind: serdejson.Value, Required: true, Validate: frameInteger(false)}, {Name: "h", Kind: serdejson.Value, Required: true, Validate: frameInteger(false)}, {Name: "fullscreen", Kind: serdejson.Bool, Default: true},
}}

func decodeFrame(raw json.RawMessage) (windows.Frame, error) {
	fields, err := serdejson.Parse(raw, rememberedFrameSchema)
	if err != nil {
		return windows.Frame{}, err
	}
	var frame windows.Frame
	for key, target := range map[string]any{"label": &frame.Label, "x": &frame.X, "y": &frame.Y, "w": &frame.W, "h": &frame.H, "fullscreen": &frame.Fullscreen} {
		if value, ok := fields[key]; ok {
			if err := json.Unmarshal(value, target); err != nil {
				return frame, err
			}
		}
	}
	return frame, nil
}
func strictKey(dec *json.Decoder, raw []byte) (string, error) {
	before := dec.InputOffset()
	token, err := dec.Token()
	if err != nil {
		return "", err
	}
	name, ok := token.(string)
	if !ok {
		return "", errors.New("map key is not a string")
	}
	encoded := bytes.TrimSpace(raw[before:dec.InputOffset()])
	encoded = bytes.TrimSpace(bytes.TrimPrefix(encoded, []byte(",")))
	wrapper := append([]byte("{"), encoded...)
	wrapper = append(wrapper, []byte(`:""}`)...)
	if _, err := serdejson.ParseStringMap(wrapper); err != nil {
		return "", err
	}
	return name, nil
}
func decodeFrames(raw json.RawMessage) (map[string]windows.Frame, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	token, err := dec.Token()
	if err != nil || token != json.Delim('{') {
		return nil, errors.New("frames is not a map")
	}
	frames := map[string]windows.Frame{}
	for dec.More() {
		key, err := strictKey(dec, raw)
		if err != nil {
			return nil, err
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return nil, err
		}
		frame, err := decodeFrame(value)
		if err != nil {
			return nil, err
		}
		frames[key] = frame
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	return frames, nil
}

var orderSchema = serdejson.Schema{Name: "Order", Fields: []serdejson.Field{{Name: "order", Kind: serdejson.Array, Required: true, Element: &serdejson.Field{Kind: serdejson.String}}}}

func decodeOrder(raw json.RawMessage) ([]string, error) {
	wrapper := append([]byte(`{"order":`), raw...)
	wrapper = append(wrapper, '}')
	fields, err := serdejson.Parse(wrapper, orderSchema)
	if err != nil {
		return nil, err
	}
	var order []string
	decodeErr := json.Unmarshal(fields["order"], &order)
	return order, decodeErr
}
func parseStore(raw []byte) (store, error) {
	result := emptyStore()
	dec := json.NewDecoder(bytes.NewReader(raw))
	token, err := dec.Token()
	if err != nil {
		return result, err
	}
	object := token == json.Delim('{')
	if !object && token != json.Delim('[') {
		return result, errors.New("store is not a structure")
	}
	seen := map[string]bool{}
	index := 0
	for dec.More() {
		key := ""
		if object {
			key, err = strictKey(dec, raw)
			if err != nil {
				return result, err
			}
		} else {
			if index >= 2 {
				return result, errors.New("extra store slot")
			}
			key = []string{"frames", "order"}[index]
			index++
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return result, err
		}
		if key != "frames" && key != "order" {
			continue
		}
		if seen[key] {
			return result, errors.New("duplicate store field")
		}
		seen[key] = true
		if key == "frames" {
			result.Frames, err = decodeFrames(value)
		} else {
			result.Order, err = decodeOrder(value)
		}
		if err != nil {
			return result, err
		}
	}
	if _, err := dec.Token(); err != nil {
		return result, err
	}
	if err := dec.Decode(new(json.RawMessage)); err != io.EOF {
		return result, errors.New("trailing store content")
	}
	return result, nil
}
func loadStore(path string) store {
	raw, err := os.ReadFile(path)
	if err != nil {
		return emptyStore()
	}
	result, err := parseStore(raw)
	if err != nil {
		return emptyStore()
	}
	return result
}
func saveStore(path string, state store) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	if err = os.WriteFile(path+".tmp", raw, 0600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}
func remember(path, route string, frame windows.Frame) error {
	state := loadStore(path)
	state.Frames[route] = frame
	order := state.Order[:0]
	for _, existing := range state.Order {
		if existing != route {
			order = append(order, existing)
		}
	}
	state.Order = append(order, route)
	for len(state.Order) > 200 {
		old := state.Order[0]
		state.Order = state.Order[1:]
		delete(state.Frames, old)
	}
	return saveStore(path, state)
}
