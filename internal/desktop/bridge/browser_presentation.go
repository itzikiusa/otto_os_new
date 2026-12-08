package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"

	"otto/internal/serdejson"
)

const MaxBrowserSurfaceRequestIDBytes = 128

type BrowserSurfaceBeginArgs struct {
	RequestID string `json:"requestId"`
}

// A begin receipt grants no active epoch or native/document parking proof.
type BrowserSurfaceBeginReceipt struct {
	RequestID string  `json:"requestId"`
	Lifetime  string  `json:"lifetime"`
	State     string  `json:"state"`
	Epoch     *string `json:"epoch"`
}

// This additive capability leaves the original BrowserService contract intact.
type BrowserPresentationService interface {
	BrowserSurfaceBegin(context.Context, Caller, BrowserSurfaceBeginArgs) (BrowserSurfaceBeginReceipt, error)
}

func decodeBrowserSurfaceBegin(raw json.RawMessage) (BrowserSurfaceBeginArgs, error) {
	invalid := func() (BrowserSurfaceBeginArgs, error) {
		return BrowserSurfaceBeginArgs{}, fmt.Errorf("%w: expected exactly requestId with 1..128 bytes", ErrArguments)
	}
	if _, err := serdejson.ParseValue(raw); err != nil {
		return invalid()
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	first, err := decoder.Token()
	if err != nil || first != json.Delim('{') {
		return invalid()
	}
	args := BrowserSurfaceBeginArgs{}
	seen := false
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil || key != "requestId" || seen {
			return invalid()
		}
		seen = true
		var value json.RawMessage
		if decoder.Decode(&value) != nil || bytes.Equal(bytes.TrimSpace(value), []byte("null")) || json.Unmarshal(value, &args.RequestID) != nil {
			return invalid()
		}
	}
	last, err := decoder.Token()
	if err != nil || last != json.Delim('}') || !seen || len(args.RequestID) < 1 || len(args.RequestID) > MaxBrowserSurfaceRequestIDBytes {
		return invalid()
	}
	var extra json.RawMessage
	if decoder.Decode(&extra) != io.EOF {
		return invalid()
	}
	return args, nil
}

func (t *Transport) installBrowserPresentations(service BrowserPresentationService) {
	t.installBrowserSurfaceOperations(service)
	t.handlers["browser_surface_begin"] = func(ctx context.Context, caller Caller, raw json.RawMessage) (any, error) {
		args, err := decodeBrowserSurfaceBegin(raw)
		if err != nil {
			return nil, err
		}
		if service == nil {
			return nil, ErrUnavailable
		}
		return service.BrowserSurfaceBegin(ctx, caller, args)
	}
}
