package orchestrator

import "otto/internal/serdejson"

// ParseAction parses original request bytes before encoding/json can perform
// whole-document prevalidation. This preserves source streaming error priority,
// leading-whitespace coordinates and strict trailing-input rejection.
func ParseAction(raw []byte) (Action, *serdejson.Error) {
	var out Action
	_, e := serdejson.ParseField(raw, serdejson.Field{Decode: func(remaining []byte) (int, *serdejson.Error) {
		value, n, e := parseActionPrefix(remaining)
		if e == nil {
			out = value
		}
		return n, e
	}})
	if e != nil {
		return Action{}, e
	}
	return out, nil
}
func ParseActionPlan(raw []byte) (ActionPlan, *serdejson.Error) {
	out := ActionPlan{}
	_, e := serdejson.ParseField(raw, serdejson.Field{Kind: serdejson.Array, Element: &serdejson.Field{Decode: func(remaining []byte) (int, *serdejson.Error) {
		value, n, e := parseActionPrefix(remaining)
		if e == nil {
			out = append(out, value)
		}
		return n, e
	}}})
	if e != nil {
		return nil, e
	}
	return out, nil
}
