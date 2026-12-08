package automation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"otto/internal/chronotime"
)

const (
	cadenceWorkerProtocolVersion = 1
	cadenceWorkerTZDBVersion     = "2025b"
	maxCadencePreviewFires       = 5
	maxCadenceFieldBytes         = 4096
)

// CadencePreviewFunc computes up to limit upcoming RFC3339 fire instants after
// from for spec in tzName using an optional verified installed worker.
// Returning an error or nil slice declines cleanly so scheduled HTTP falls back
// transparently to native PreviewTaskFireTimes.
type CadencePreviewFunc func(ctx context.Context, spec json.RawMessage, tzName string, from chronotime.Time, limit int) ([]string, error)

type cadenceWorkerRequest struct {
	Version int                    `json:"version"`
	Input   cadenceWorkerPreviewIn `json:"input"`
}

type cadenceWorkerPreviewIn struct {
	Op    string          `json:"op"`
	Spec  json.RawMessage `json:"spec"`
	Zone  string          `json:"zone"`
	TZDB  string          `json:"tzdb"`
	Now   chronotime.Time `json:"now"`
	Limit int             `json:"limit"`
}

type cadenceWorkerResponse struct {
	Version int `json:"version"`
	Output  *struct {
		Value []chronotime.Time `json:"value"`
	} `json:"output"`
	Error string `json:"error"`
}

var allowedCadenceScheduleFields = []string{"cadence", "every_min", "at", "weekday", "expr", "run_at"}

// boundedCadenceSpec strips every field outside the six pure schedule keys and
// rejects nested objects, arrays, or oversized strings so no incidental secret,
// prompt, or credential marker can ever cross the installed worker pipe.
func boundedCadenceSpec(raw json.RawMessage) (json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var decoded any
	if err := dec.Decode(&decoded); err != nil {
		return nil, err
	}
	obj, ok := decoded.(map[string]any)
	if !ok {
		return json.RawMessage("null"), nil
	}
	filtered := make(map[string]any, len(allowedCadenceScheduleFields))
	for _, key := range allowedCadenceScheduleFields {
		val, exists := obj[key]
		if !exists {
			continue
		}
		switch v := val.(type) {
		case map[string]any, []any:
			return nil, errors.New("cadence worker spec field must be primitive")
		case string:
			if len(v) > maxCadenceFieldBytes {
				return nil, errors.New("cadence worker spec string exceeds bound")
			}
		}
		filtered[key] = val
	}
	return json.Marshal(filtered)
}

func knownCadenceZoneRange(zoneName string, at chronotime.Time) bool {
	if zoneName == "" || zoneName == "UTC" {
		return true
	}
	y := time.Unix(at.Unix(), 0).UTC().Year()
	return y >= 1900 && y <= 2098
}

// NewProtocolCadencePreviewer builds a stateless CadencePreviewFunc backed by
// an injected worker_protocol=1 newline-delimited JSON transport (such as the
// installed otto-plugin-personal-agents worker). Any protocol, range, or
// monotonicity error declines cleanly so scheduled HTTP falls back to native
// PreviewTaskFireTimes with zero state mutation.
func NewProtocolCadencePreviewer(exchange func(context.Context, []byte) ([]byte, error)) CadencePreviewFunc {
	return func(ctx context.Context, spec json.RawMessage, tzName string, from chronotime.Time, limit int) ([]string, error) {
		if exchange == nil {
			return nil, errors.New("cadence worker exchange not configured")
		}
		if limit < 1 || limit > maxCadencePreviewFires {
			return nil, errors.New("cadence preview limit out of bounds")
		}
		zoneName := strings.TrimSpace(tzName)
		if zoneName == "" {
			zoneName = "UTC"
		}
		if !knownCadenceZoneRange(zoneName, from) {
			return nil, errors.New("cadence preview start instant outside worker tz range")
		}
		bounded, err := boundedCadenceSpec(spec)
		if err != nil {
			return nil, err
		}
		frame, err := json.Marshal(cadenceWorkerRequest{
			Version: cadenceWorkerProtocolVersion,
			Input: cadenceWorkerPreviewIn{
				Op:    "preview",
				Spec:  bounded,
				Zone:  zoneName,
				TZDB:  cadenceWorkerTZDBVersion,
				Now:   from,
				Limit: limit,
			},
		})
		if err != nil {
			return nil, err
		}
		rawReply, err := exchange(ctx, append(frame, '\n'))
		if err != nil {
			return nil, err
		}
		var reply cadenceWorkerResponse
		if err := json.Unmarshal(rawReply, &reply); err != nil {
			return nil, err
		}
		if reply.Version != cadenceWorkerProtocolVersion || reply.Error != "" || reply.Output == nil {
			return nil, errors.New("cadence worker declined preview")
		}
		if len(reply.Output.Value) > limit {
			return nil, errors.New("cadence worker returned too many fires")
		}
		out := make([]string, 0, len(reply.Output.Value))
		cursor := from
		for _, fire := range reply.Output.Value {
			if !fire.After(cursor) || !knownCadenceZoneRange(zoneName, fire) {
				return nil, errors.New("cadence worker returned non-monotonic or out-of-range fire")
			}
			out = append(out, fire.RFC3339())
			cursor = fire
		}
		return out, nil
	}
}
