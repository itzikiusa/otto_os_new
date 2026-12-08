// Package model holds usage DTOs shared with its durable journal, without a
// storage or process dependency.
package model

import (
	"encoding/json"
	"otto/internal/serdejson"
)

type Event struct {
	TS               *string `json:"ts,omitempty"`
	WorkspaceID      string  `json:"workspace_id"`
	SessionID        string  `json:"session_id"`
	Provider         string  `json:"provider"`
	Model            string  `json:"model"`
	Kind             string  `json:"kind"`
	InputTokens      uint64  `json:"input_tokens"`
	OutputTokens     uint64  `json:"output_tokens"`
	CacheReadTokens  uint64  `json:"cache_read_tokens"`
	CacheWriteTokens uint64  `json:"cache_write_tokens"`
	CostUSD          float64 `json:"cost_usd"`
	DurationMS       uint64  `json:"duration_ms"`
	RepoID           string  `json:"repo_id,omitempty"`
	Branch           string  `json:"branch,omitempty"`
	PRNumber         string  `json:"pr_number,omitempty"`
	StoryID          string  `json:"story_id,omitempty"`
	SwarmTaskID      string  `json:"swarm_task_id,omitempty"`
	WorkflowID       string  `json:"workflow_id,omitempty"`
	Channel          string  `json:"channel,omitempty"`
	ReviewID         string  `json:"review_id,omitempty"`
	Origin           string  `json:"origin,omitempty"`
}

func eventFields() []serdejson.Field {
	fields := []serdejson.Field{{Name: "ts", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "workspace_id", Kind: serdejson.String, Required: true}, {Name: "session_id", Kind: serdejson.String, Required: true}, {Name: "provider", Kind: serdejson.String, Required: true}, {Name: "model", Kind: serdejson.String, Default: true}, {Name: "kind", Kind: serdejson.String, Required: true}}
	for _, key := range []string{"input_tokens", "output_tokens", "cache_read_tokens", "cache_write_tokens"} {
		fields = append(fields, serdejson.Field{Name: key, Kind: serdejson.Uint64, Default: true})
	}
	fields = append(fields, serdejson.Field{Name: "cost_usd", Kind: serdejson.Float64, Default: true}, serdejson.Field{Name: "duration_ms", Kind: serdejson.Uint64, Default: true})
	for _, key := range []string{"repo_id", "branch", "pr_number", "story_id", "swarm_task_id", "workflow_id", "channel", "review_id", "origin"} {
		fields = append(fields, serdejson.Field{Name: key, Kind: serdejson.String, Default: true})
	}
	return fields
}
func decodeEventFields(fields map[string]json.RawMessage, out *Event) error {
	// Re-encode only exact selected keys after Serde validation, so Go's
	// case-insensitive field matching cannot consume source-ignored keys.
	if raw, ok := fields["cost_usd"]; ok {
		number, err := serdejson.NormalizeNumber(string(raw))
		if err != nil {
			return err
		}
		fields["cost_usd"] = json.RawMessage(number)
	}
	b, e := json.Marshal(fields)
	if e != nil {
		return e
	}
	type plain Event
	var v plain
	if e = json.Unmarshal(b, &v); e != nil {
		return e
	}
	*out = Event(v)
	return nil
}
func (e *Event) UnmarshalJSON(raw []byte) error {
	fields, err := serdejson.Parse(raw, serdejson.Schema{Name: "UsageEvent", Fields: eventFields()})
	if err != nil {
		return err
	}
	return decodeEventFields(fields, e)
}

type sourceFloat float64

func (f sourceFloat) MarshalJSON() ([]byte, error) { return serdejson.MarshalFloat64(float64(f)), nil }

func (e Event) MarshalJSON() ([]byte, error) {
	// Ordered struct mirrors source Serde output and supports nonfinite f64 =>null.
	type serial struct {
		TS               *string     `json:"ts,omitempty"`
		WorkspaceID      string      `json:"workspace_id"`
		SessionID        string      `json:"session_id"`
		Provider         string      `json:"provider"`
		Model            string      `json:"model"`
		Kind             string      `json:"kind"`
		InputTokens      uint64      `json:"input_tokens"`
		OutputTokens     uint64      `json:"output_tokens"`
		CacheReadTokens  uint64      `json:"cache_read_tokens"`
		CacheWriteTokens uint64      `json:"cache_write_tokens"`
		CostUSD          sourceFloat `json:"cost_usd"`
		DurationMS       uint64      `json:"duration_ms"`
		RepoID           string      `json:"repo_id,omitempty"`
		Branch           string      `json:"branch,omitempty"`
		PRNumber         string      `json:"pr_number,omitempty"`
		StoryID          string      `json:"story_id,omitempty"`
		SwarmTaskID      string      `json:"swarm_task_id,omitempty"`
		WorkflowID       string      `json:"workflow_id,omitempty"`
		Channel          string      `json:"channel,omitempty"`
		ReviewID         string      `json:"review_id,omitempty"`
		Origin           string      `json:"origin,omitempty"`
	}
	return json.Marshal(serial{e.TS, e.WorkspaceID, e.SessionID, e.Provider, e.Model, e.Kind, e.InputTokens, e.OutputTokens, e.CacheReadTokens, e.CacheWriteTokens, sourceFloat(e.CostUSD), e.DurationMS, e.RepoID, e.Branch, e.PRNumber, e.StoryID, e.SwarmTaskID, e.WorkflowID, e.Channel, e.ReviewID, e.Origin})
}

type DurableEvent struct {
	EventID string
	Event   Event
}

func (d DurableEvent) MarshalJSON() ([]byte, error) {
	b, e := json.Marshal(d.Event)
	if e != nil {
		return nil, e
	}
	id, _ := json.Marshal(d.EventID)
	return []byte("{\"event_id\":" + string(id) + "," + string(b[1:])), nil
}
func (d *DurableEvent) UnmarshalJSON(raw []byte) error {
	fields, err := serdejson.Parse(raw, serdejson.Schema{Name: "DurableEvent", Fields: []serdejson.Field{{Name: "event_id", Kind: serdejson.String, Required: true}}, Flatten: &serdejson.Schema{Name: "UsageEvent", Fields: eventFields()}})
	if err != nil {
		return err
	}
	var out DurableEvent
	if e := json.Unmarshal(fields["event_id"], &out.EventID); e != nil {
		return e
	}
	delete(fields, "event_id")
	if e := decodeEventFields(fields, &out.Event); e != nil {
		return e
	}
	*d = out
	return nil
}

// DecodeEvent preserves serde_json::from_str's incremental error precedence.
// Callers parsing raw source payloads must use this entry point: json.Unmarshal
// validates the entire document before invoking a custom UnmarshalJSON method.
func DecodeEvent(raw []byte) (Event, error) {
	var out Event
	err := out.UnmarshalJSON(raw)
	return out, err
}

func DecodeDurableEvent(raw []byte) (DurableEvent, error) {
	var out DurableEvent
	err := out.UnmarshalJSON(raw)
	return out, err
}
