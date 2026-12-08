// Package events ports the bounded daemon bus and shared socket fanout without
// exposing a WebSocket endpoint or bypassing its future authorization layer.
package events

import (
	"encoding/json"
	"strconv"
	"sync"
)

// Event preserves the source enum's type tag and streaming classification.
// Clone must return independently owned mutable fields. Built-in variants
// implement that ownership rule; additional domain variants are ported explicitly.
type Event interface {
	json.Marshaler
	TypeName() string
	IsStreaming() bool
	Clone() Event
}

type Notice struct {
	Level string `json:"level"`
	Title string `json:"title"`
	Body  string `json:"body"`
}

func (e Notice) TypeName() string  { return "notice" }
func (e Notice) IsStreaming() bool { return false }
func (e Notice) Clone() Event      { return e }
func (e Notice) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Type  string `json:"type"`
		Level string `json:"level"`
		Title string `json:"title"`
		Body  string `json:"body"`
	}{e.TypeName(), e.Level, e.Title, e.Body})
}

type TranscriptLive struct {
	WorkspaceID string  `json:"workspace_id"`
	SessionID   string  `json:"session_id"`
	Text        string  `json:"text"`
	Input       string  `json:"input"`
	Status      string  `json:"status"`
	Branch      *string `json:"branch"`
}

func (e TranscriptLive) TypeName() string  { return "transcript_live" }
func (e TranscriptLive) IsStreaming() bool { return true }
func (e TranscriptLive) Clone() Event {
	if e.Branch != nil {
		branch := *e.Branch
		e.Branch = &branch
	}
	return e
}
func (e TranscriptLive) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Type        string  `json:"type"`
		WorkspaceID string  `json:"workspace_id"`
		SessionID   string  `json:"session_id"`
		Text        string  `json:"text"`
		Input       string  `json:"input"`
		Status      string  `json:"status"`
		Branch      *string `json:"branch"`
	}{e.TypeName(), e.WorkspaceID, e.SessionID, e.Text, e.Input, e.Status, e.Branch})
}

type TranscriptAppended struct {
	WorkspaceID string `json:"workspace_id"`
	SessionID   string `json:"session_id"`
	Cursor      string `json:"cursor"`
	// The source deliberately stores turns as serde_json::Value, rather than
	// coupling otto-core to a provider's transcript representation.
	Turns []json.RawMessage `json:"turns"`
}

// RepoChangedMaxPaths mirrors the source producer's threshold for unknown paths.
const RepoChangedMaxPaths = 64

func (e TranscriptAppended) TypeName() string  { return "transcript_appended" }
func (e TranscriptAppended) IsStreaming() bool { return true }
func (e TranscriptAppended) Clone() Event {
	turns := make([]json.RawMessage, len(e.Turns))
	for i, turn := range e.Turns {
		turns[i] = append(json.RawMessage(nil), turn...)
	}
	e.Turns = turns
	return e
}
func (e TranscriptAppended) MarshalJSON() ([]byte, error) {
	turns := e.Turns
	if turns == nil {
		turns = []json.RawMessage{}
	}
	return json.Marshal(struct {
		Type        string            `json:"type"`
		WorkspaceID string            `json:"workspace_id"`
		SessionID   string            `json:"session_id"`
		Cursor      string            `json:"cursor"`
		Turns       []json.RawMessage `json:"turns"`
	}{e.TypeName(), e.WorkspaceID, e.SessionID, e.Cursor, turns})
}

// Frame owns one event and caches successful or failed serialization once. Its
// immutable text string is shared by every socket; no per-socket JSON copy.
type Frame struct {
	event Event
	once  sync.Once
	text  string
	err   error
}

func NewFrame(event Event) *Frame { return &Frame{event: event.Clone()} }
func (f *Frame) Event() Event     { return f.event.Clone() }

// Inspect lends the shared event to a trusted internal, read-only callback.
// The callback MUST NOT mutate the event, retain it, or retain its payloads.
// Copy out only owned scalar routing facts. Use Event for an owned mutable copy.
// This avoids cloning large transcript/trail payloads per socket merely to
// inspect their workspace/session/user IDs before shared serialization.
func (f *Frame) Inspect(read func(Event)) { read(f.event) }

func (f *Frame) TypeName() string { return f.event.TypeName() }
func (f *Frame) Text() (string, error) {
	f.once.Do(func() {
		var data []byte
		data, f.err = f.event.MarshalJSON()
		if f.err == nil {
			f.text = string(data)
		}
	})
	return f.text, f.err
}

// ResyncFrame is the existing per-connection loss marker, not a bus event.
func ResyncFrame(skipped uint64) string {
	return `{"type":"resync","skipped":` + strconv.FormatUint(skipped, 10) + `}`
}
