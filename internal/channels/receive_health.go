package channels

import (
	"math"
	"sort"
	"strings"
	"sync"

	"otto/internal/channelmodel"
	"otto/internal/chronotime"
)

type ListenerState string

const (
	ListenerWaitingForToken ListenerState = "waiting_for_token"
	ListenerConnecting      ListenerState = "connecting"
	ListenerConnected       ListenerState = "connected"
	ListenerReconnecting    ListenerState = "reconnecting"
	ListenerFailing         ListenerState = "failing"
	ListenerConflict        ListenerState = "conflict"
)
const MaxRejectedSenders = 10

type RejectedSender struct {
	User string          `json:"user"`
	Name *string         `json:"name,omitempty"`
	At   chronotime.Time `json:"at"`
}
type ListenerStatus struct {
	WorkspaceID     string               `json:"workspace_id"`
	Channel         channelmodel.Channel `json:"channel"`
	State           ListenerState        `json:"state"`
	Detail          *string              `json:"detail,omitempty"`
	Since           chronotime.Time      `json:"since"`
	ConnectedAt     *chronotime.Time     `json:"connected_at,omitempty"`
	LastEventAt     *chronotime.Time     `json:"last_event_at,omitempty"`
	LastError       *string              `json:"last_error,omitempty"`
	LastErrorAt     *chronotime.Time     `json:"last_error_at,omitempty"`
	Failures        uint32               `json:"failures"`
	RejectedSenders []RejectedSender     `json:"rejected_senders,omitempty"`
	generation      uint64
}
type listenerKey struct {
	workspace string
	channel   channelmodel.Channel
}
type ListenerHealth struct {
	mu      sync.Mutex
	next    uint64
	entries map[listenerKey]ListenerStatus
}

func NewListenerHealth() *ListenerHealth {
	return &ListenerHealth{next: 1, entries: make(map[listenerKey]ListenerStatus)}
}

var defaultListenerHealth = NewListenerHealth()

func DefaultListenerHealth() *ListenerHealth { return defaultListenerHealth }

type Health struct {
	registry   *ListenerHealth
	key        listenerKey
	generation uint64
}

func healthClip(s string) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) > 300 {
		return string(r[:300]) + "…"
	}
	return string(r)
}
func healthString(s string) *string { return &s }
func equalHealthDetail(a, b *string) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}
func (r *ListenerHealth) reset(ws string, channel channelmodel.Channel, state ListenerState, detail *string) Health {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.entries == nil {
		r.entries = make(map[listenerKey]ListenerStatus)
	}
	if r.next == 0 {
		r.next = 1
	}
	key := listenerKey{ws, channel}
	now := chronotime.Now()
	if detail != nil {
		detail = healthString(healthClip(*detail))
	}
	prev, ok := r.entries[key]
	since := now
	if ok && prev.State == state && equalHealthDetail(prev.Detail, detail) {
		since = prev.Since
	}
	generation := r.next
	r.next++
	r.entries[key] = ListenerStatus{WorkspaceID: ws, Channel: channel, State: state, Detail: detail, Since: since, LastEventAt: prev.LastEventAt, RejectedSenders: prev.RejectedSenders, generation: generation}
	return Health{r, key, generation}
}
func (r *ListenerHealth) Begin(ws string, c channelmodel.Channel) Health {
	return r.reset(ws, c, ListenerConnecting, nil)
}
func (r *ListenerHealth) WaitingForToken(ws string, c channelmodel.Channel, reason string) {
	r.reset(ws, c, ListenerWaitingForToken, &reason)
}
func (r *ListenerHealth) Conflict(ws string, c channelmodel.Channel, reason string) {
	r.reset(ws, c, ListenerConflict, &reason)
}
func (r *ListenerHealth) Remove(ws string, c channelmodel.Channel) {
	r.mu.Lock()
	delete(r.entries, listenerKey{ws, c})
	r.mu.Unlock()
}
func healthClone[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}
func cloneListenerStatus(s ListenerStatus) ListenerStatus {
	s.Detail = healthClone(s.Detail)
	s.ConnectedAt = healthClone(s.ConnectedAt)
	s.LastEventAt = healthClone(s.LastEventAt)
	s.LastError = healthClone(s.LastError)
	s.LastErrorAt = healthClone(s.LastErrorAt)
	s.RejectedSenders = append([]RejectedSender(nil), s.RejectedSenders...)
	for i := range s.RejectedSenders {
		s.RejectedSenders[i].Name = healthClone(s.RejectedSenders[i].Name)
	}
	return s
}
func (r *ListenerHealth) Snapshot(ws string) []ListenerStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []ListenerStatus{}
	for _, s := range r.entries {
		if s.WorkspaceID == ws {
			out = append(out, cloneListenerStatus(s))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Channel < out[j].Channel })
	return out
}
func (r *ListenerHealth) Rejected(ws string, c channelmodel.Channel, user string, name *string) {
	user = strings.TrimSpace(user)
	if user == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	key := listenerKey{ws, c}
	s, ok := r.entries[key]
	if !ok {
		return
	}
	if name != nil {
		value := healthClip(*name)
		name = nil
		if value != "" {
			name = &value
		}
	}
	out := []RejectedSender{{User: healthClip(user), Name: name, At: chronotime.Now()}}
	for _, v := range s.RejectedSenders {
		if v.User != user {
			out = append(out, v)
		}
	}
	if len(out) > MaxRejectedSenders {
		out = out[:MaxRejectedSenders]
	}
	s.RejectedSenders = out
	r.entries[key] = s
}
func (h Health) update(f func(*ListenerStatus)) {
	if h.registry == nil {
		return
	}
	r := h.registry
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.entries[h.key]
	if ok && s.generation == h.generation {
		f(&s)
		r.entries[h.key] = s
	}
}
func enterListener(s *ListenerStatus, state ListenerState) {
	if s.State != state {
		s.State = state
		s.Since = chronotime.Now()
	}
}
func (h Health) Connected() {
	h.update(func(s *ListenerStatus) {
		if s.State != ListenerConnected {
			now := chronotime.Now()
			s.ConnectedAt = &now
		}
		enterListener(s, ListenerConnected)
		s.Detail = nil
		s.Failures = 0
	})
}
func (h Health) Failed(reason string, permanent bool) {
	reason = healthClip(reason)
	h.update(func(s *ListenerStatus) {
		now := chronotime.Now()
		state := ListenerReconnecting
		if permanent {
			state = ListenerFailing
		}
		enterListener(s, state)
		s.ConnectedAt = nil
		if s.Failures < math.MaxUint32 {
			s.Failures++
		}
		s.Detail = &reason
		s.LastError = &reason
		s.LastErrorAt = &now
	})
}
func (h Health) Reconnecting(reason string) {
	reason = healthClip(reason)
	h.update(func(s *ListenerStatus) {
		enterListener(s, ListenerReconnecting)
		s.ConnectedAt = nil
		s.Detail = &reason
	})
}
func (h Health) Event() {
	h.update(func(s *ListenerStatus) { now := chronotime.Now(); s.LastEventAt = &now })
}
