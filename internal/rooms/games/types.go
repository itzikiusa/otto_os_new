// Package games is the source memory-only game relay. It has no owner API,
// persistence, session authority, network listener or autonomous maintenance.
package games

import (
	_ "embed"
	"encoding/json"
	"otto/internal/core"
	"otto/internal/orderedjson"
)

//go:embed assets/catalog.json
var catalogJSON []byte
var catalog = func() map[GameKind]struct {
	Capacity int      `json:"capacity"`
	Maps     []string `json:"maps"`
} {
	var v struct {
		Games map[GameKind]struct {
			Capacity int      `json:"capacity"`
			Maps     []string `json:"maps"`
		} `json:"games"`
	}
	if e := json.Unmarshal(catalogJSON, &v); e != nil {
		panic("compiled room game catalog is invalid")
	}
	return v.Games
}()

type GameKind string

const (
	Shooter GameKind = "shooter"
	Kart    GameKind = "kart"
)

func (k GameKind) Maps() []string { return append([]string{}, catalog[k].Maps...) }
func (k GameKind) Capacity() int  { return catalog[k].Capacity }

type Config struct {
	Game GameKind `json:"game"`
	Map  string   `json:"map"`
}
type Role string

const (
	Host  Role = "host"
	Guest Role = "guest"
)

type Phase string

const (
	Lobby    Phase = "lobby"
	Playing  Phase = "playing"
	Finished Phase = "finished"
	Closed   Phase = "closed"
)

type Credential struct {
	RoomID    string  `json:"room_id"`
	MemberID  string  `json:"member_id"`
	Role      Role    `json:"role"`
	Token     string  `json:"token"`
	Config    Config  `json:"config"`
	Invite    *string `json:"invite,omitempty"`
	InviteURL *string `json:"invite_url,omitempty"`
}
type MemberView struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Role      Role   `json:"role"`
	Slot      int    `json:"slot"`
	Connected bool   `json:"connected"`
	Ready     bool   `json:"ready"`
	Left      bool   `json:"left"`
	Rematch   bool   `json:"rematch"`
}
type View struct {
	ID         string       `json:"id"`
	Config     Config       `json:"config"`
	Round      uint64       `json:"round"`
	Generation uint64       `json:"generation"`
	Phase      Phase        `json:"phase"`
	Paused     bool         `json:"paused"`
	Members    []MemberView `json:"members"`
}

// Value is an immutable source JSON Value. The zero value is JSON null. Parsed
// objects preserve insertion order and duplicate replacement position; callers
// receive owned copies, never the relay's internal mutable object storage.
type Value struct{ value any }

func ParseValue(raw []byte) (Value, error)   { v, e := orderedjson.Decode(raw); return Value{v}, e }
func (v Value) Interface() any               { return orderedjson.Clone(v.value) }
func (v Value) MarshalJSON() ([]byte, error) { return orderedjson.Marshal(v.value) }
func (v Value) clone() Value                 { return Value{orderedjson.Clone(v.value)} }
func (v Value) object() bool                 { _, ok := v.value.(*orderedjson.Object); return ok }

type CommandKind string

const (
	Ready    CommandKind = "ready"
	Start    CommandKind = "start"
	Snapshot CommandKind = "snapshot"
	Input    CommandKind = "input"
	Finish   CommandKind = "finish"
	Rematch  CommandKind = "rematch"
	Leave    CommandKind = "leave"
	Ping     CommandKind = "ping"
)

// Command is the typed domain input, not a permissive JSON request decoder.
// Strict tagged-envelope decoding belongs to the separately reviewed adapter.
type Command struct {
	Type                   CommandKind
	Ready                  bool
	Round, Generation, Seq uint64
	Data                   Value
	Result                 Value
}
type EventKind string

const (
	StateEvent    EventKind = "state"
	SnapshotEvent EventKind = "snapshot"
	InputEvent    EventKind = "input"
	FinishedEvent EventKind = "finished"
	ErrorEvent    EventKind = "error"
	ClosedEvent   EventKind = "closed"
	PongEvent     EventKind = "pong"
)

type Event struct {
	Type                   EventKind
	Room                   *View
	Round, Generation, Seq uint64
	Slot                   int
	Data                   Value
	Result                 Value
	Message, Reason        string
}

func (e Event) clone() Event {
	if e.Room != nil {
		v := *e.Room
		v.Members = append([]MemberView{}, v.Members...)
		e.Room = &v
	}
	e.Data = e.Data.clone()
	e.Result = e.Result.clone()
	return e
}

// Target constants cannot be reassigned by a host while relays are running.
type Target int

const (
	All    Target = -1
	Guests Target = -2
)

func One(slot int) Target { return Target(slot) }
func (t Target) Includes(slot int) bool {
	return t == All || t == Guests && slot != 0 || t >= 0 && int(t) == slot
}

type Notice struct {
	To    Target
	Event Event
}

func (n Notice) clone() Notice { n.Event = n.Event.clone(); return n }

// MarshalJSON emits only the fields of the selected source tagged variant.
func (e Event) MarshalJSON() ([]byte, error) {
	o := orderedjson.New()
	o.Set("type", string(e.Type))
	switch e.Type {
	case StateEvent:
		if e.Room == nil {
			return nil, core.Error{Kind: core.Invalid, Detail: "game state event requires room"}
		}
		o.Set("room", e.Room)
	case SnapshotEvent, InputEvent:
		o.Set("round", e.Round)
		o.Set("generation", e.Generation)
		o.Set("seq", e.Seq)
		if e.Type == InputEvent {
			o.Set("slot", e.Slot)
		}
		o.Set("data", e.Data.value)
	case FinishedEvent:
		o.Set("round", e.Round)
		o.Set("generation", e.Generation)
		o.Set("result", e.Result.value)
	case ErrorEvent:
		o.Set("message", e.Message)
	case ClosedEvent:
		o.Set("reason", e.Reason)
	case PongEvent:
	default:
		return nil, core.Error{Kind: core.Invalid, Detail: "Invalid game event"}
	}
	return orderedjson.Marshal(o)
}
