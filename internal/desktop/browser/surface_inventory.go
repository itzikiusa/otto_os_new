package browser

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"

	"otto/internal/serdejson"
)

var errSurfaceInventory = errors.New("native browser surface inventory did not prove the requested scoped state")

// Native inventories are trusted transport inputs, but malformed/duplicate or
// incomplete observations cannot become positive managed receipts.
func uniqueSurfaceJSON(raw []byte) error {
	if _, err := serdejson.ParseValue(raw); err != nil {
		return errSurfaceInventory
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var value func() error
	value = func() error {
		token, err := d.Token()
		if err != nil {
			return err
		}
		delimiter, compound := token.(json.Delim)
		if !compound {
			return nil
		}
		switch delimiter {
		case '{':
			seen := map[string]bool{}
			for d.More() {
				keyToken, err := d.Token()
				key, ok := keyToken.(string)
				if err != nil || !ok || seen[key] {
					return errSurfaceInventory
				}
				seen[key] = true
				if err := value(); err != nil {
					return err
				}
			}
			end, err := d.Token()
			if err != nil || end != json.Delim('}') {
				return errSurfaceInventory
			}
		case '[':
			for d.More() {
				if err := value(); err != nil {
					return err
				}
			}
			end, err := d.Token()
			if err != nil || end != json.Delim(']') {
				return errSurfaceInventory
			}
		default:
			return errSurfaceInventory
		}
		return nil
	}
	if err := value(); err != nil {
		return err
	}
	var extra json.RawMessage
	if d.Decode(&extra) != io.EOF {
		return errSurfaceInventory
	}
	return nil
}
func validateSurfaceInventory(raw json.RawMessage, desired, selected string) error {
	if err := uniqueSurfaceJSON(raw); err != nil {
		return errSurfaceInventory
	}
	type rectangle struct {
		X      *float64 `json:"x"`
		Y      *float64 `json:"y"`
		Width  *float64 `json:"width"`
		Height *float64 `json:"height"`
	}
	type tab struct {
		ID      *string    `json:"id"`
		URL     *string    `json:"url"`
		Visible *bool      `json:"visible"`
		Rect    *rectangle `json:"rect"`
	}
	var inventory struct {
		Tabs *[]tab `json:"tabs"`
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&inventory) != nil || inventory.Tabs == nil {
		return errSurfaceInventory
	}
	seen := map[string]bool{}
	selectedFound := false
	for _, entry := range *inventory.Tabs {
		if entry.ID == nil || entry.URL == nil || entry.Visible == nil || entry.Rect == nil || seen[*entry.ID] {
			return errSurfaceInventory
		}
		seen[*entry.ID] = true
		for _, dimension := range []*float64{entry.Rect.X, entry.Rect.Y, entry.Rect.Width, entry.Rect.Height} {
			if dimension == nil || math.IsNaN(*dimension) || math.IsInf(*dimension, 0) {
				return errSurfaceInventory
			}
		}
		if *entry.Rect.Width <= 0 || *entry.Rect.Height <= 0 {
			return errSurfaceInventory
		}
		if desired == "resumed" && selected != "" && *entry.ID == selected {
			selectedFound = true
			if !*entry.Visible {
				return errSurfaceInventory
			}
		} else if *entry.Visible {
			return errSurfaceInventory
		}
	}
	if desired == "retired" && len(*inventory.Tabs) != 0 {
		return errSurfaceInventory
	}
	if desired == "resumed" && selected != "" && !selectedFound {
		return errSurfaceInventory
	}
	return nil
}
