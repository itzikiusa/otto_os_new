package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"strconv"

	"otto/internal/serdejson"
)

type BrowserSurfaceTransitionArgs struct {
	RequestID   string  `json:"requestId"`
	Lifetime    string  `json:"lifetime"`
	Revision    string  `json:"revision"`
	Desired     string  `json:"desired"`
	SelectedTab string  `json:"selectedTab,omitempty"`
	Rect        *Bounds `json:"rect,omitempty"`
}
type BrowserSurfaceTransitionReceipt struct {
	RequestID string  `json:"requestId"`
	Lifetime  string  `json:"lifetime"`
	Revision  string  `json:"revision"`
	State     string  `json:"state"`
	Epoch     *string `json:"epoch"`
}
type BrowserSurfaceCommandArgs struct {
	RequestID string  `json:"requestId"`
	Lifetime  string  `json:"lifetime"`
	Epoch     string  `json:"epoch"`
	Sequence  string  `json:"sequence"`
	Operation string  `json:"operation"`
	ID        string  `json:"id"`
	URL       string  `json:"url,omitempty"`
	Rect      *Bounds `json:"rect,omitempty"`
	JS        string  `json:"js,omitempty"`
}
type BrowserSurfaceService interface {
	BrowserSurfaceTransition(context.Context, Caller, BrowserSurfaceTransitionArgs) (BrowserSurfaceTransitionReceipt, error)
	BrowserSurfaceCommand(context.Context, Caller, BrowserSurfaceCommandArgs) (json.RawMessage, error)
}

func SurfaceOrdinal(raw string) (uint64, error) {
	value, err := strconv.ParseUint(raw, 10, 64)
	if err != nil || value == 0 || strconv.FormatUint(value, 10) != raw {
		return 0, fmt.Errorf("%w: expected positive canonical uint64 decimal text", ErrArguments)
	}
	return value, nil
}
func surfaceObject(raw json.RawMessage) (map[string]json.RawMessage, error) {
	if _, err := serdejson.ParseValue(raw); err != nil {
		return nil, ErrArguments
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	first, err := d.Token()
	if err != nil || first != json.Delim('{') {
		return nil, ErrArguments
	}
	out := map[string]json.RawMessage{}
	for d.More() {
		token, err := d.Token()
		key, ok := token.(string)
		if err != nil || !ok {
			return nil, ErrArguments
		}
		if _, duplicate := out[key]; duplicate {
			return nil, ErrArguments
		}
		var value json.RawMessage
		if d.Decode(&value) != nil {
			return nil, ErrArguments
		}
		out[key] = value
	}
	last, err := d.Token()
	if err != nil || last != json.Delim('}') {
		return nil, ErrArguments
	}
	var extra json.RawMessage
	if d.Decode(&extra) != io.EOF {
		return nil, ErrArguments
	}
	return out, nil
}
func surfaceString(fields map[string]json.RawMessage, key string) (string, error) {
	raw, ok := fields[key]
	if !ok || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return "", ErrArguments
	}
	var value string
	if json.Unmarshal(raw, &value) != nil {
		return "", ErrArguments
	}
	return value, nil
}
func surfaceKeys(fields map[string]json.RawMessage, keys ...string) bool {
	allowed := map[string]bool{}
	for _, key := range keys {
		allowed[key] = true
	}
	for key := range fields {
		if !allowed[key] {
			return false
		}
	}
	return true
}
func surfaceRect(raw json.RawMessage) (*Bounds, error) {
	fields, err := surfaceObject(raw)
	if err != nil || len(fields) != 4 || !surfaceKeys(fields, "x", "y", "width", "height") {
		return nil, ErrArguments
	}
	var values [4]float64
	for i, key := range []string{"x", "y", "width", "height"} {
		value, ok := fields[key]
		if !ok || bytes.Equal(bytes.TrimSpace(value), []byte("null")) || json.Unmarshal(value, &values[i]) != nil || math.IsNaN(values[i]) || math.IsInf(values[i], 0) {
			return nil, ErrArguments
		}
	}
	return &Bounds{X: values[0], Y: values[1], Width: values[2], Height: values[3]}, nil
}
func surfaceToken(value string) bool { return len(value) > 0 && len(value) <= 256 }
func decodeSurfaceTransition(raw json.RawMessage) (BrowserSurfaceTransitionArgs, error) {
	var a BrowserSurfaceTransitionArgs
	fields, err := surfaceObject(raw)
	if err != nil || !surfaceKeys(fields, "requestId", "lifetime", "revision", "desired", "selectedTab", "rect") {
		return a, ErrArguments
	}
	for key, target := range map[string]*string{"requestId": &a.RequestID, "lifetime": &a.Lifetime, "revision": &a.Revision, "desired": &a.Desired} {
		value, err := surfaceString(fields, key)
		if err != nil {
			return a, err
		}
		*target = value
	}
	if _, err := SurfaceOrdinal(a.Revision); err != nil {
		return a, err
	}
	if !surfaceToken(a.Lifetime) || len(a.RequestID) > MaxBrowserSurfaceRequestIDBytes || a.RequestID != a.Lifetime+":r:"+a.Revision {
		return a, ErrArguments
	}
	_, selected := fields["selectedTab"]
	rectRaw, rect := fields["rect"]
	if selected != rect {
		return a, ErrArguments
	}
	switch a.Desired {
	case "parked", "retired":
		if selected {
			return a, ErrArguments
		}
	case "resumed":
		if selected {
			a.SelectedTab, err = surfaceString(fields, "selectedTab")
			if err != nil || a.SelectedTab == "" {
				return a, ErrArguments
			}
			a.Rect, err = surfaceRect(rectRaw)
			if err != nil || a.Rect.Width <= 0 || a.Rect.Height <= 0 {
				return a, ErrArguments
			}
		}
	default:
		return a, ErrArguments
	}
	return a, nil
}
func decodeSurfaceCommand(raw json.RawMessage) (BrowserSurfaceCommandArgs, error) {
	var a BrowserSurfaceCommandArgs
	fields, err := surfaceObject(raw)
	if err != nil {
		return a, err
	}
	for key, target := range map[string]*string{"requestId": &a.RequestID, "lifetime": &a.Lifetime, "epoch": &a.Epoch, "sequence": &a.Sequence, "operation": &a.Operation, "id": &a.ID} {
		value, err := surfaceString(fields, key)
		if err != nil {
			return a, err
		}
		*target = value
	}
	if _, err := SurfaceOrdinal(a.Sequence); err != nil {
		return a, err
	}
	if !surfaceToken(a.Lifetime) || !surfaceToken(a.Epoch) || len(a.RequestID) > MaxBrowserSurfaceRequestIDBytes || a.RequestID != a.Lifetime+":e:"+a.Epoch+":s:"+a.Sequence {
		return a, ErrArguments
	}
	keys := []string{"requestId", "lifetime", "epoch", "sequence", "operation", "id"}
	switch a.Operation {
	case "open":
		keys = append(keys, "url", "rect")
		a.URL, err = surfaceString(fields, "url")
		if err == nil {
			a.Rect, err = surfaceRect(fields["rect"])
		}
	case "bounds":
		keys = append(keys, "rect")
		a.Rect, err = surfaceRect(fields["rect"])
	case "navigate":
		keys = append(keys, "url")
		a.URL, err = surfaceString(fields, "url")
	case "eval":
		keys = append(keys, "js")
		a.JS, err = surfaceString(fields, "js")
	case "reload", "show", "hide", "close", "devtools":
	default:
		return a, ErrArguments
	}
	if err != nil || !surfaceKeys(fields, keys...) {
		return a, ErrArguments
	}
	return a, nil
}
func (t *Transport) installBrowserSurfaceOperations(service BrowserPresentationService) {
	operations, _ := service.(BrowserSurfaceService)
	t.handlers["browser_surface_transition"] = func(ctx context.Context, caller Caller, raw json.RawMessage) (any, error) {
		args, err := decodeSurfaceTransition(raw)
		if err != nil {
			return nil, err
		}
		if operations == nil {
			return nil, ErrUnavailable
		}
		return operations.BrowserSurfaceTransition(ctx, caller, args)
	}
	t.handlers["browser_surface_command"] = func(ctx context.Context, caller Caller, raw json.RawMessage) (any, error) {
		args, err := decodeSurfaceCommand(raw)
		if err != nil {
			return nil, err
		}
		if operations == nil {
			return nil, ErrUnavailable
		}
		return operations.BrowserSurfaceCommand(ctx, caller, args)
	}
}
