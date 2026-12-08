package sharemanagement

import (
	"context"
	"encoding/json"
	"otto/internal/auth"
	"otto/internal/orderedjson"
	"otto/internal/settings"
	"otto/internal/state"
	"strconv"
	"strings"
)

type SecurityPostureResponse struct {
	NetworkListener                bool    `json:"network_listener"`
	NetworkListenerPort            *uint16 `json:"network_listener_port"`
	LoopbackOnly                   bool    `json:"loopback_only"`
	NetworkListenerRestartRequired bool    `json:"network_listener_restart_required"`
	ActiveAPITokens                int64   `json:"active_api_tokens"`
}

func sourcePort(s string) *uint16 {
	if strings.HasPrefix(s, "+") {
		s = s[1:]
	}
	if s == "" {
		return nil
	}
	for _, c := range []byte(s) {
		if c < '0' || c > '9' {
			return nil
		}
	}
	value, e := strconv.ParseUint(s, 10, 16)
	if e != nil {
		return nil
	}
	p := uint16(value)
	return &p
}

// SecurityPosture derives the source snapshot without caching transport facts.
// A nil observer truthfully means no live LAN listener for this application.
func SecurityPosture(ctx context.Context, s *state.Store, view TransportView, baseURL string) (SecurityPostureResponse, error) {
	raw, e := settings.New(s).Get(ctx, "network_listener")
	if e != nil {
		return SecurityPostureResponse{}, e
	}
	enabled := false
	var desired *uint16
	if raw != nil {
		value, e := orderedjson.Decode(raw)
		if e != nil {
			return SecurityPostureResponse{}, e
		}
		if object, ok := value.(*orderedjson.Object); ok {
			if v, ok := object.Get("enabled"); ok {
				enabled, _ = v.(bool)
			}
			if v, ok := object.Get("port"); ok {
				if number, ok := v.(json.Number); ok {
					desired = sourcePort(string(number))
				}
			}
		}
	}
	if desired == nil {
		if i := strings.LastIndexByte(baseURL, ':'); i >= 0 {
			desired = sourcePort(baseURL[i+1:])
		}
	}
	var live *uint16
	if view != nil {
		if p, ok := view.LivePort(); ok {
			live = &p
		}
	}
	serving := live != nil
	mismatch := enabled != serving || (enabled && (desired == nil || live == nil || *desired != *live))
	n, e := auth.New(s).CountActiveAPITokens(ctx)
	if e != nil {
		return SecurityPostureResponse{}, e
	}
	return SecurityPostureResponse{serving, live, !serving, mismatch, n}, nil
}
