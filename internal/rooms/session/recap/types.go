package recap

import (
	"encoding/json"
	"otto/internal/orderedjson"
)

const Quota uint64 = 512 * 1024 * 1024

type SummaryStatus string

const (
	SummaryIdle      SummaryStatus = "idle"
	SummaryQueued    SummaryStatus = "queued"
	SummaryRunning   SummaryStatus = "running"
	SummaryReady     SummaryStatus = "ready"
	SummaryError     SummaryStatus = "error"
	SummaryCancelled SummaryStatus = "cancelled"
)

type Metadata struct {
	ID                string        `json:"id"`
	OwnerID           string        `json:"owner_id"`
	RoomID            string        `json:"room_id"`
	SessionID         string        `json:"session_id"`
	SessionTitle      string        `json:"session_title"`
	CreatedAt         string        `json:"created_at"`
	UpdatedAt         string        `json:"updated_at"`
	Status            State         `json:"status"`
	CaptureEpoch      uint64        `json:"capture_epoch"`
	BytesUsed         uint64        `json:"bytes_used"`
	QuotaBytes        uint64        `json:"quota_bytes"`
	LastSeq           uint64        `json:"last_seq"`
	SpeechAvailable   bool          `json:"speech_available"`
	SpeechError       *string       `json:"speech_error"`
	SummaryStatus     SummaryStatus `json:"summary_status"`
	SummaryError      *string       `json:"summary_error"`
	SummaryThroughSeq *uint64       `json:"summary_through_seq"`
}

func (m Metadata) clone() Metadata {
	if m.SpeechError != nil {
		s := *m.SpeechError
		m.SpeechError = &s
	}
	if m.SummaryError != nil {
		s := *m.SummaryError
		m.SummaryError = &s
	}
	if m.SummaryThroughSeq != nil {
		n := *m.SummaryThroughSeq
		m.SummaryThroughSeq = &n
	}
	return m
}

type Revision struct {
	Metadata       Metadata `json:"metadata"`
	EventsRevision string   `json:"events_revision"`
	DraftRevision  *string  `json:"draft_revision"`
}
type Draft struct {
	Overview       string   `json:"overview"`
	Decisions      []string `json:"decisions"`
	Actions        []string `json:"actions"`
	OpenQuestions  []string `json:"open_questions"`
	Coverage       []string `json:"coverage"`
	SourceEventIDs []uint64 `json:"source_event_ids"`
}
type Capture struct {
	PendingJobs        uint32   `json:"pending_jobs"`
	ID                 string   `json:"id"`
	State              State    `json:"state"`
	Epoch              uint64   `json:"epoch"`
	ConsentedMemberIDs []string `json:"consented_member_ids"`
	Reason             *string  `json:"reason"`
	StartedAt          *string  `json:"started_at"`
}
type Event struct {
	Seq          uint64    `json:"seq"`
	CreatedAt    string    `json:"created_at"`
	CaptureEpoch uint64    `json:"capture_epoch"`
	Payload      EventData `json:"payload"`
}
type Detail struct {
	Metadata   Metadata `json:"metadata"`
	Events     []Event  `json:"events"`
	NextCursor *uint64  `json:"next_cursor"`
	Draft      *Draft   `json:"draft"`
}

// EventData owns a source-typed, canonical payload. Callers cannot mutate the
// bytes retained by the archive or inject an unrecognized event variant.
type EventData struct {
	kind string
	raw  json.RawMessage
}

func (e EventData) Kind() string { return e.kind }
func (e EventData) MarshalJSON() ([]byte, error) {
	if e.raw == nil {
		return []byte("null"), nil
	}
	return append([]byte(nil), e.raw...), nil
}
func (e *EventData) UnmarshalJSON(raw []byte) error {
	v, err := decodePayload(raw)
	if err == nil {
		*e = v
	}
	return err
}
func Payload(kind string, fields map[string]any) (EventData, error) {
	o := orderedjson.New()
	o.Set("type", kind)
	for key, value := range fields {
		o.Set(key, value)
	}
	raw, err := orderedjson.Marshal(o)
	if err != nil {
		return EventData{}, err
	}
	return decodePayload(raw)
}
func Gap(kind string, memberID, sourceID *string, reason string) EventData {
	e, err := Payload("gap", map[string]any{"kind": kind, "member_id": memberID, "source_id": sourceID, "reason": reason})
	if err != nil {
		panic(err)
	}
	return e
}
func Terminal(data string) EventData {
	e, err := Payload("terminal", map[string]any{"data_base64": data})
	if err != nil {
		panic(err)
	}
	return e
}
func CaptureEvent(state State, reason, startedAt *string) EventData {
	e, err := Payload("capture", map[string]any{"state": state, "reason": reason, "started_at": startedAt})
	if err != nil {
		panic(err)
	}
	return e
}
