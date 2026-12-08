package panes

import (
	"context"
	"encoding/json"
	"otto/internal/desktop/nativebridge"
)

type focusPlatform struct {
	result    json.RawMessage
	failure   error
	operation string
}

func (p *focusPlatform) bind(string, string, nativebridge.NativeView) error { return nil }
func (p *focusPlatform) execute(_ context.Context, op string, _ any) (json.RawMessage, error) {
	p.operation = op
	return p.result, p.failure
}
func (p *focusPlatform) close(context.Context) error { return nil }
