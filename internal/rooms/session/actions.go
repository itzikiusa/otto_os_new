package session

import (
	"otto/internal/chronotime"
	"slices"
)

type Action struct {
	Type                   string
	Epoch                  uint64
	Allow                  bool
	MemberID               string
	Role                   Role
	Text, Nonce            string
	Joined, Muted, Allowed bool
	Title                  string
	Width, Height          uint32
	SourceID               string
	SourceGeneration       uint64
	Tier                   Tier
	To                     string
	Generation             uint64
	Media                  Value
	Blocked                bool
	ClearEpoch, GrantEpoch uint64
	Tool                   Tool
	Points                 []Point
	Enabled                bool
}
type EffectKind uint8

const (
	NoEffect EffectKind = iota
	DriverEffect
	EndEffect
)

type Effect struct {
	Kind   EffectKind
	Driver *string
}

// Apply does not publish a state sentinel: the host must apply its returned
// PTY-authority effect and resynchronize the actual manager before publishing.
func (r *Room) Apply(actor string, a Action) (Effect, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.apply(actor, a)
}
func (r *Room) apply(actor string, a Action) (Effect, error) {
	if _, err := r.member(actor); err != nil {
		return Effect{}, err
	}
	if a.Type == "heartbeat" {
		r.members[actor].heartbeat = r.now()
		return Effect{}, nil
	}
	if a.Type == "leave" {
		return r.removeMember(actor, actor)
	}
	if _, err := r.admitted(actor); err != nil {
		return Effect{}, err
	}
	if err := r.members[actor].actionRate.TakeAt(r.now(), 48, 80, RateLimited); err != nil {
		return Effect{}, err
	}
	switch a.Type {
	case "recap_consent", "recap_start", "recap_pause", "recap_stop":
		return Effect{}, r.recapAction(actor, a)
	case "admit":
		return Effect{}, r.admit(actor, a.MemberID, a.Role)
	case "reject":
		if err := r.requireHost(actor); err != nil {
			return Effect{}, err
		}
		m, err := r.member(a.MemberID)
		if err != nil {
			return Effect{}, err
		}
		if m.view.Admission != Pending {
			return Effect{}, invalid("Member is not waiting")
		}
		return r.removeMember(actor, a.MemberID)
	case "remove":
		if err := r.requireHost(actor); err != nil {
			return Effect{}, err
		}
		return r.removeMember(actor, a.MemberID)
	case "end":
		if err := r.requireHost(actor); err != nil {
			return Effect{}, err
		}
		return Effect{Kind: EndEffect}, nil
	case "role":
		if err := r.requireHost(actor); err != nil {
			return Effect{}, err
		}
		m, err := r.admitted(a.MemberID)
		if err != nil {
			return Effect{}, err
		}
		if a.MemberID == r.host || a.Role == Host {
			return Effect{}, forbidden("Host ownership cannot be transferred")
		}
		m.view.Role = a.Role
		m.view.ControlRequested = false
		if r.driver == a.MemberID && a.Role == Viewer {
			r.driver = r.host
			return Effect{Kind: DriverEffect}, nil
		}
	case "request_control":
		if r.members[actor].view.Role != Editor {
			return Effect{}, forbidden("View-only members cannot control the terminal")
		}
		r.members[actor].view.ControlRequested = true
	case "grant_control":
		if err := r.requireHost(actor); err != nil {
			return Effect{}, err
		}
		m, err := r.admitted(a.MemberID)
		if err != nil {
			return Effect{}, err
		}
		if !m.view.Connected || m.view.Role == Viewer {
			return Effect{}, forbidden("Driver must be a connected editor")
		}
		r.driver = a.MemberID
		m.view.ControlRequested = false
		var driver *string
		if a.MemberID != r.host {
			id := a.MemberID
			driver = &id
		}
		return Effect{Kind: DriverEffect, Driver: driver}, nil
	case "release_control":
		if r.driver != actor && actor != r.host {
			return Effect{}, forbidden("You do not control the terminal")
		}
		r.driver = r.host
		return Effect{Kind: DriverEffect}, nil
	case "chat":
		if a.Nonce == "" || len(a.Nonce) > 128 || trim(a.Text) == "" || len(a.Text) > 4096 {
			return Effect{}, invalid("Message must contain 1–4096 UTF8 bytes and a nonce up to 128 bytes")
		}
		if slices.ContainsFunc(r.messages, func(m Message) bool { return m.MemberID == actor && m.Nonce == a.Nonce }) {
			return Effect{}, nil
		}
		m := r.members[actor]
		if err := m.chatRate.TakeAt(r.now(), 5, 10, RateLimited); err != nil {
			return Effect{}, err
		}
		r.nextMessage++
		at, _ := chronotime.FromTime(r.now())
		r.messages = append(r.messages, Message{Seq: r.nextMessage, MemberID: actor, Name: m.view.Name, Text: a.Text, Nonce: a.Nonce, CreatedAt: at.RFC3339()})
		r.recordPayload("chat", map[string]any{"message": r.messages[len(r.messages)-1]})
		if len(r.messages) > 200 {
			r.messages = slices.Delete(r.messages, 0, 1)
		}
	case "audio_applied":
		if err := r.requireHost(actor); err != nil {
			return Effect{}, err
		}
		if a.Epoch != r.audioEpoch {
			return Effect{}, invalid("Audio coordination epoch expired")
		}
		r.audioEnforcedEpoch = a.Epoch
		r.audioPendingSince = nil
	case "audio":
		if a.Joined && actor != r.host && (r.members[r.host] == nil || !r.members[r.host].view.AudioJoined) {
			return Effect{}, forbidden("The host must join audio first")
		}
		m := r.members[actor]
		m.view.AudioJoined = a.Joined
		m.view.Muted = a.Muted || !a.Joined || m.view.RoomMuted
		if actor == r.host && !a.Joined {
			for _, m := range r.members {
				m.view.AudioJoined = false
				m.view.Muted = true
			}
		}
		r.audioChanged()
		r.recapAudioChanged()
	case "mute":
		if err := r.requireHost(actor); err != nil {
			return Effect{}, err
		}
		m, err := r.admitted(a.MemberID)
		if err != nil {
			return Effect{}, err
		}
		m.view.RoomMuted = a.Muted
		m.view.Muted = true
		r.audioChanged()
		r.recapAudioChanged()
	case "signal":
		source, err := r.admitted(actor)
		if err != nil {
			return Effect{}, err
		}
		target, err := r.admitted(a.To)
		if err != nil {
			return Effect{}, err
		}
		if actor == a.To || (actor != r.host && a.To != r.host) || !source.view.Connected || !target.view.Connected || a.Generation != target.view.Generation {
			return Effect{}, forbidden("Signaling requires a live host-to-guest connection")
		}
		raw, err := a.Media.MarshalJSON()
		if err != nil {
			return Effect{}, invalid("Invalid signaling")
		}
		if len(raw) > 32768 {
			return Effect{}, invalid("Signaling exceeds 32 KiB")
		}
		to := a.To
		r.event(&to, Event{Type: "signal", From: actor, To: a.To, Generation: source.view.Generation, Media: a.Media})
	case "request_present", "grant_present", "start_present", "stop_present", "update_present", "subscribe":
		if err := r.presentationAction(actor, a); err != nil {
			return Effect{}, err
		}
	case "request_annotation", "grant_annotation", "revoke_annotation", "annotation", "clear_annotations", "undo_annotation", "annotations_enabled":
		if err := r.annotationAction(actor, a); err != nil {
			return Effect{}, err
		}
	case "request_ice":
		if err := r.members[actor].iceRate.TakeAt(r.now(), 1.0/30.0, 2, RateLimited); err != nil {
			return Effect{}, err
		}
	default:
		return Effect{}, invalid("Invalid room action")
	}
	return Effect{}, nil
}
func (r *Room) removeMember(actor, id string) (Effect, error) {
	m, err := r.member(id)
	if err != nil {
		return Effect{}, err
	}
	if actor != id {
		if err := r.requireHost(actor); err != nil {
			return Effect{}, err
		}
	}
	if id == r.host {
		if actor != r.host {
			return Effect{}, forbidden("Cannot remove the host")
		}
		return Effect{Kind: EndEffect}, nil
	}
	wasAdmitted := m.view.Admission == Admitted
	r.withdrawMedia(id)
	delete(r.members, id)
	if wasAdmitted {
		r.recapInterrupt("A participant left or was removed", false)
	}
	if r.driver == id {
		r.driver = r.host
		return Effect{Kind: DriverEffect}, nil
	}
	return Effect{}, nil
}
func (r *Room) event(to *string, event Event) {
	r.recordEvent(event)
	r.signal.send(Notice{To: to, Event: event})
}
