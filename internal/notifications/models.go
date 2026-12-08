// Package notifications persists the notification center; events.Notice is a
// different transient event and must never substitute for the stored domain.
package notifications

import (
	"encoding/json"
	"otto/internal/chronotime"
	"otto/internal/events"
	"otto/internal/serdejson"
)

type Notice struct {
	ID        string                `json:"id"`
	CreatedAt chronotime.Time       `json:"created_at"`
	Read      bool                  `json:"read"`
	Kind      events.NoticeKind     `json:"kind"`
	Severity  events.NoticeSeverity `json:"severity"`
	Title     string                `json:"title"`
	Body      string                `json:"body"`
	SourceKey *string               `json:"source_key"`
	Action    *events.NoticeAction  `json:"action"`
}
type NewNotice struct {
	Kind        events.NoticeKind
	Severity    events.NoticeSeverity
	Title, Body string
	SourceKey   *string
	Action      *events.NoticeAction
	UserID      *string
}

// Access's zero value is source NoticeAccess::All. A nonnil user sees globals
// plus their own rows but may mutate only their own rows (including empty ID).
type Access struct{ UserID *string }
type NotificationSettings struct {
	ExpiryThresholdDays uint32 `json:"expiry_threshold_days"`
	NativeEnabled       bool   `json:"native_enabled"`
	SessionEvents       bool   `json:"session_events"`
	NativeOnWaiting     bool   `json:"native_on_waiting"`
}

func DefaultSettings() NotificationSettings { return NotificationSettings{3, true, true, true} }

var settingsSchema = serdejson.Schema{Name: "NotificationSettings", Fields: []serdejson.Field{
	{Name: "expiry_threshold_days", Kind: serdejson.Uint32, Required: true},
	{Name: "native_enabled", Kind: serdejson.Bool, Required: true},
	{Name: "session_events", Kind: serdejson.Bool, Required: true},
	{Name: "native_on_waiting", Kind: serdejson.Bool, Default: true},
}}

func (s *NotificationSettings) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, settingsSchema)
	if e != nil {
		return e
	}
	v := NotificationSettings{NativeOnWaiting: true}
	for _, f := range []struct {
		name string
		dst  any
	}{{"expiry_threshold_days", &v.ExpiryThresholdDays}, {"native_enabled", &v.NativeEnabled}, {"session_events", &v.SessionEvents}, {"native_on_waiting", &v.NativeOnWaiting}} {
		if b, ok := fields[f.name]; ok {
			if e := json.Unmarshal(b, f.dst); e != nil {
				return e
			}
		}
	}
	*s = v
	return nil
}

// NoticeAction is an internally tagged Serde enum: strict buffered Content is
// captured before payload dispatch, unlike the outer ordinary Notice struct.
func decodeAction(raw []byte) (events.NoticeAction, error) {
	variants := []string{"open_url", "open_session", "reauth", "open_route"}
	tag := serdejson.Field{Name: "type", Kind: serdejson.VariantIdentifier, Variants: variants, Required: true}
	head, e := serdejson.Parse(raw, serdejson.Schema{Name: "internally tagged enum NoticeAction", StrictUnknown: true, Flatten: &serdejson.Schema{Name: "tagged content", StrictUnknown: true}, Fields: []serdejson.Field{tag}})
	if e != nil {
		return events.NoticeAction{}, e
	}
	var kind string
	if e := json.Unmarshal(head["type"], &kind); e != nil {
		return events.NoticeAction{}, e
	}
	fields := []serdejson.Field{tag}
	switch kind {
	case "open_url":
		fields = append(fields, serdejson.Field{Name: "url", Kind: serdejson.String, Required: true})
	case "open_session":
		fields = append(fields, serdejson.Field{Name: "session_id", Kind: serdejson.String, Required: true})
	case "reauth":
		fields = append(fields, serdejson.Field{Name: "target", Kind: serdejson.String, Required: true})
	case "open_route":
		fields = append(fields, serdejson.Field{Name: "route", Kind: serdejson.String, Required: true}, serdejson.Field{Name: "workspace_id", Kind: serdejson.String, Nullable: true, Default: true})
	}
	if _, e := serdejson.ParseContent(raw, serdejson.Schema{Name: "variant NoticeAction::" + kind, Fields: fields}); e != nil {
		return events.NoticeAction{}, e
	}
	var v events.NoticeAction
	e2 := json.Unmarshal(raw, &v)
	return v, e2
}

func (n *Notice) UnmarshalJSON(raw []byte) error {
	schema := serdejson.Schema{Name: "Notice", Fields: []serdejson.Field{
		{Name: "id", Kind: serdejson.String, Required: true},
		{Name: "created_at", Kind: serdejson.String, Required: true, Validate: func(b json.RawMessage) error { var t chronotime.Time; return json.Unmarshal(b, &t) }},
		{Name: "read", Kind: serdejson.Bool, Required: true},
		{Name: "kind", Kind: serdejson.Enum, Variants: []string{"credential", "session", "system"}, Required: true},
		{Name: "severity", Kind: serdejson.Enum, Variants: []string{"info", "warn", "error"}, Required: true},
		{Name: "title", Kind: serdejson.String, Required: true},
		{Name: "body", Kind: serdejson.String, Required: true},
		{Name: "source_key", Kind: serdejson.String, Nullable: true},
		{Name: "action", Kind: serdejson.Value, Nullable: true, Validate: func(b json.RawMessage) error { _, e := decodeAction(b); return e }},
	}}
	fields, e := serdejson.Parse(raw, schema)
	if e != nil {
		return e
	}
	var v Notice
	for _, f := range []struct {
		name string
		dst  any
	}{{"id", &v.ID}, {"created_at", &v.CreatedAt}, {"read", &v.Read}, {"title", &v.Title}, {"body", &v.Body}, {"source_key", &v.SourceKey}} {
		if b, ok := fields[f.name]; ok {
			if e := json.Unmarshal(b, f.dst); e != nil {
				return e
			}
		}
	}
	kind, e2 := serdejson.ParseEnum(fields["kind"], []string{"credential", "session", "system"})
	if e2 != nil {
		return e2
	}
	v.Kind = events.NoticeKind(kind)
	severity, e2 := serdejson.ParseEnum(fields["severity"], []string{"info", "warn", "error"})
	if e2 != nil {
		return e2
	}
	v.Severity = events.NoticeSeverity(severity)
	if b, ok := fields["action"]; ok && string(b) != "null" {
		a, e := decodeAction(b)
		if e != nil {
			return e
		}
		v.Action = &a
	}
	*n = v
	return nil
}
