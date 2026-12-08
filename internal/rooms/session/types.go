// Package session owns ordinary ephemeral session rooms, independently of the
// game relay. Host PTY authority and recap capture are composed separately.
package session

import (
	"errors"
	"otto/internal/orderedjson"
	"otto/internal/rooms/games"
	"otto/internal/rooms/session/recap"
)

type Role string

const (
	Host   Role = "host"
	Viewer Role = "viewer"
	Editor Role = "editor"
)

type Admission string

const (
	Pending  Admission = "pending"
	Admitted Admission = "admitted"
)

type Tool string

const (
	Pointer   Tool = "pointer"
	Highlight Tool = "highlight"
	Pen       Tool = "pen"
)

type Tier string

const (
	Hidden  Tier = "hidden"
	Preview Tier = "preview"
	Grid    Tier = "grid"
	Full    Tier = "full"
)

type Credential struct {
	RoomID   string `json:"room_id"`
	MemberID string `json:"member_id"`
	Token    string `json:"token"`
}
type MemberView struct {
	ID                 string    `json:"id"`
	Name               string    `json:"name"`
	Role               Role      `json:"role"`
	Admission          Admission `json:"admission"`
	Connected          bool      `json:"connected"`
	Generation         uint64    `json:"generation"`
	ControlRequested   bool      `json:"control_requested"`
	AudioJoined        bool      `json:"audio_joined"`
	Muted              bool      `json:"muted"`
	RoomMuted          bool      `json:"room_muted"`
	PresenterRequested bool      `json:"presenter_requested"`
	PresenterAllowed   bool      `json:"presenter_allowed"`
}
type Message struct {
	Seq       uint64 `json:"seq"`
	MemberID  string `json:"member_id"`
	Name      string `json:"name"`
	Text      string `json:"text"`
	Nonce     string `json:"nonce"`
	CreatedAt string `json:"created_at"`
}
type Presentation struct {
	ID         string `json:"id"`
	MemberID   string `json:"member_id"`
	Generation uint64 `json:"generation"`
	Title      string `json:"title"`
	Width      uint32 `json:"width"`
	Height     uint32 `json:"height"`
	ClearEpoch uint64 `json:"clear_epoch"`
}
type Grant struct {
	SourceID  string `json:"source_id"`
	MemberID  string `json:"member_id"`
	Requested bool   `json:"requested"`
	Allowed   bool   `json:"allowed"`
	Blocked   bool   `json:"blocked"`
	Epoch     uint64 `json:"epoch"`
}
type Point struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

func (p Point) MarshalJSON() ([]byte, error) {
	o := orderedjson.New()
	o.Set("x", p.X)
	o.Set("y", p.Y)
	return orderedjson.Marshal(o)
}

type Annotation struct {
	ID               string  `json:"id"`
	SourceID         string  `json:"source_id"`
	SourceGeneration uint64  `json:"source_generation"`
	ClearEpoch       uint64  `json:"clear_epoch"`
	GrantEpoch       uint64  `json:"grant_epoch"`
	MemberID         string  `json:"member_id"`
	Tool             Tool    `json:"tool"`
	Points           []Point `json:"points"`
	ExpiresAt        string  `json:"expires_at"`
}
type Snapshot struct {
	Recap              *recap.Capture  `json:"recap,omitempty"`
	RoomID             string          `json:"room_id"`
	MemberID           string          `json:"member_id"`
	Admission          Admission       `json:"admission"`
	SessionID          *string         `json:"session_id,omitempty"`
	SessionTitle       *string         `json:"session_title,omitempty"`
	Provider           *string         `json:"provider,omitempty"`
	HostMemberID       *string         `json:"host_member_id,omitempty"`
	DriverMemberID     *string         `json:"driver_member_id,omitempty"`
	GrantEpoch         *uint64         `json:"grant_epoch,omitempty"`
	ExpiresAt          *string         `json:"expires_at,omitempty"`
	Members            *[]MemberView   `json:"members,omitempty"`
	Messages           *[]Message      `json:"messages,omitempty"`
	Presentations      *[]Presentation `json:"presentations,omitempty"`
	AnnotationGrants   *[]Grant        `json:"annotation_grants,omitempty"`
	Annotations        *[]Annotation   `json:"annotations,omitempty"`
	AnnotationsEnabled *bool           `json:"annotations_enabled,omitempty"`
	AudioEpoch         *uint64         `json:"audio_epoch,omitempty"`
	AudioEnforcedEpoch *uint64         `json:"audio_enforced_epoch,omitempty"`
}

// Opaque JSON values use the already source-validated immutable room primitive.
type Value = games.Value
type IceServer struct {
	URLs       []string `json:"urls"`
	Username   *string  `json:"username,omitempty"`
	Credential *string  `json:"credential,omitempty"`
}
type Event struct {
	Type                                string
	Room                                *Snapshot
	IceServers                          []IceServer
	RelayConfigured, RelayOnly          bool
	ExpiresAt, From, To                 string
	Generation                          uint64
	Media                               Value
	MemberID, SourceID                  string
	SourceGeneration                    uint64
	Tier                                Tier
	Annotation                          *Annotation
	ClearEpoch                          uint64
	AnnotationID, Reason, Code, Message string
}

func (e Event) MarshalJSON() ([]byte, error) {
	o := orderedjson.New()
	o.Set("type", e.Type)
	switch e.Type {
	case "snapshot":
		o.Set("room", e.Room)
	case "heartbeat":
	case "ice":
		o.Set("ice_servers", e.IceServers)
		o.Set("relay_configured", e.RelayConfigured)
		o.Set("relay_only", e.RelayOnly)
		o.Set("expires_at", e.ExpiresAt)
	case "signal":
		o.Set("from", e.From)
		o.Set("to", e.To)
		o.Set("generation", e.Generation)
		o.Set("media", e.Media)
	case "subscription":
		o.Set("member_id", e.MemberID)
		o.Set("source_id", e.SourceID)
		o.Set("source_generation", e.SourceGeneration)
		o.Set("tier", e.Tier)
	case "annotation":
		o.Set("annotation", e.Annotation)
	case "clear_annotations":
		o.Set("source_id", e.SourceID)
		o.Set("clear_epoch", e.ClearEpoch)
	case "annotation_removed":
		o.Set("source_id", e.SourceID)
		o.Set("annotation_id", e.AnnotationID)
	case "ended":
		o.Set("reason", e.Reason)
	case "error":
		o.Set("code", e.Code)
		o.Set("message", e.Message)
	default:
		return nil, errors.New("invalid room event")
	}
	return orderedjson.Marshal(o)
}

type Notice struct {
	State bool
	To    *string
	Event Event
}

func (n Notice) clone() Notice {
	if n.Event.Room != nil {
		s := n.Event.Room.clone()
		n.Event.Room = &s
	}
	if n.To != nil {
		id := *n.To
		n.To = &id
	}
	if n.Event.Annotation != nil {
		a := *n.Event.Annotation
		a.Points = append([]Point{}, a.Points...)
		n.Event.Annotation = &a
	}
	if n.Event.IceServers != nil {
		servers := make([]IceServer, len(n.Event.IceServers))
		for i, s := range n.Event.IceServers {
			s.URLs = append([]string{}, s.URLs...)
			if s.Username != nil {
				v := *s.Username
				s.Username = &v
			}
			if s.Credential != nil {
				v := *s.Credential
				s.Credential = &v
			}
			servers[i] = s
		}
		n.Event.IceServers = servers
	}
	return n
}

func copied[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}
func copiedSlice[T any](p *[]T) *[]T {
	if p == nil {
		return nil
	}
	v := append([]T{}, (*p)...)
	return &v
}
func (s Snapshot) clone() Snapshot {
	s.SessionID = copied(s.SessionID)
	s.SessionTitle = copied(s.SessionTitle)
	s.Provider = copied(s.Provider)
	s.HostMemberID = copied(s.HostMemberID)
	s.DriverMemberID = copied(s.DriverMemberID)
	s.GrantEpoch = copied(s.GrantEpoch)
	s.ExpiresAt = copied(s.ExpiresAt)
	s.Members = copiedSlice(s.Members)
	s.Messages = copiedSlice(s.Messages)
	s.Presentations = copiedSlice(s.Presentations)
	s.AnnotationGrants = copiedSlice(s.AnnotationGrants)
	s.Annotations = copiedSlice(s.Annotations)
	if s.Annotations != nil {
		for i := range *s.Annotations {
			a := &(*s.Annotations)[i]
			a.Points = append([]Point{}, a.Points...)
		}
	}
	s.AnnotationsEnabled = copied(s.AnnotationsEnabled)
	s.AudioEpoch = copied(s.AudioEpoch)
	s.AudioEnforcedEpoch = copied(s.AudioEnforcedEpoch)
	if s.Recap != nil {
		view := *s.Recap
		view.ConsentedMemberIDs = append([]string{}, view.ConsentedMemberIDs...)
		view.Reason = copied(view.Reason)
		view.StartedAt = copied(view.StartedAt)
		s.Recap = &view
	}
	return s
}
