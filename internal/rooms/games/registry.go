package games

import (
	"crypto/rand"
	"fmt"
	"otto/internal/core"
	"otto/internal/rooms/capability"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	Grace            = 20 * time.Second
	MaxMemberEntries = 16
	RateLimited      = "Too many game messages"
)

type Options struct{ Now func() time.Time }
type Registry struct {
	mu    sync.Mutex
	rooms map[string]*Room
	now   func() time.Time
}

func NewRegistry(options ...Options) *Registry {
	now := time.Now
	if len(options) > 0 && options[0].Now != nil {
		now = options[0].Now
	}
	return &Registry{rooms: make(map[string]*Room), now: now}
}

type member struct {
	view            MemberView
	hash            capability.Digest
	connection      uint64
	disconnected    *time.Time
	seq             uint64
	stream, control capability.Bucket
}
type Room struct {
	mu                sync.Mutex
	id, owner         string
	config            Config
	created           time.Time
	invite            *capability.Digest
	members           []member
	round, generation uint64
	phase             Phase
	result            *Value
	tx                *notices
	now               func() time.Time
}

func errKind(k core.Kind, s string) error { return core.Error{Kind: k, Detail: s} }
func conflict(s string) error             { return errKind(core.Conflict, s) }
func displayName(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" || !utf8.ValidString(s) || utf8.RuneCountInString(s) > 40 || strings.ContainsFunc(s, unicode.IsControl) {
		return "", errKind(core.Invalid, "Enter a name of 1–40 characters")
	}
	return s, nil
}
func uuid() (string, error) {
	var b [16]byte
	if _, e := rand.Read(b[:]); e != nil {
		return "", errKind(core.Internal, "could not issue game identifier")
	}
	b[6] = b[6]&15 | 64
	b[8] = b[8]&63 | 128
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:]), nil
}
func newMember(name string, role Role, slot int, hash capability.Digest, now time.Time) (member, error) {
	id, e := uuid()
	return member{view: MemberView{ID: id, Name: name, Role: role, Slot: slot}, hash: hash, disconnected: &now, stream: capability.NewBucket(now, 90), control: capability.NewBucket(now, 15)}, e
}
func (r *Registry) Create(owner, display string, cfg Config) (Credential, error) {
	name, e := displayName(display)
	if e != nil {
		return Credential{}, e
	}
	if !slices.Contains(cfg.Game.Maps(), cfg.Map) {
		return Credential{}, errKind(core.Invalid, "Choose a map for this game")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	active := 0
	for id, room := range r.rooms {
		room.mu.Lock()
		room.maintain(r.now())
		if room.phase == Closed {
			delete(r.rooms, id)
		} else if room.owner == owner {
			active++
		}
		room.mu.Unlock()
	}
	if len(r.rooms) >= 32 || active >= 2 {
		return Credential{}, conflict("Game room limit reached; close an existing game")
	}
	token, hash, e := capability.Issue()
	if e != nil {
		return Credential{}, e
	}
	invite, ih, e := capability.Issue()
	if e != nil {
		return Credential{}, e
	}
	id, e := uuid()
	if e != nil {
		return Credential{}, e
	}
	now := r.now()
	host, e := newMember(name, Host, 0, hash, now)
	if e != nil {
		return Credential{}, e
	}
	room := &Room{id: id, owner: owner, config: cfg, created: now, invite: &ih, members: []member{host}, round: 1, phase: Lobby, tx: newNotices(), now: r.now}
	r.rooms[id] = room
	return Credential{RoomID: id, MemberID: host.view.ID, Role: Host, Token: token, Config: cfg, Invite: &invite}, nil
}
func (r *Registry) Get(id string) (*Room, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	room := r.rooms[id]
	if room == nil {
		return nil, errKind(core.NotFound, "Game room not found")
	}
	return room, nil
}
func (r *Registry) Forget(id string) { r.mu.Lock(); delete(r.rooms, id); r.mu.Unlock() }
func (r *Registry) Join(id, invite, display string) (Credential, error) {
	name, e := displayName(display)
	if e != nil {
		return Credential{}, e
	}
	if !capability.WellFormed(invite) {
		return Credential{}, errKind(core.Unauthorized, "")
	}
	room, e := r.Get(id)
	if e != nil {
		return Credential{}, e
	}
	room.mu.Lock()
	defer room.mu.Unlock()
	if e = room.live(); e != nil {
		return Credential{}, e
	}
	if room.invite == nil || !room.invite.Matches(invite) || room.now().Sub(room.created) > 600*time.Second {
		return Credential{}, errKind(core.Unauthorized, "")
	}
	if room.activeCount() >= room.config.Game.Capacity() || len(room.members) >= MaxMemberEntries || room.phase != Lobby {
		return Credential{}, conflict("Game room is full")
	}
	token, hash, e := capability.Issue()
	if e != nil {
		return Credential{}, e
	}
	guest, e := newMember(name, Guest, len(room.members), hash, room.now())
	if e != nil {
		return Credential{}, e
	}
	room.members = append(room.members, guest)
	room.changed()
	return Credential{RoomID: id, MemberID: guest.view.ID, Role: Guest, Token: token, Config: room.config}, nil
}
func (r *Registry) Authenticate(id, token string) (int, error) {
	if !capability.WellFormed(token) {
		return 0, errKind(core.Unauthorized, "")
	}
	room, e := r.Get(id)
	if e != nil {
		return 0, e
	}
	room.mu.Lock()
	defer room.mu.Unlock()
	if e = room.live(); e != nil {
		return 0, e
	}
	for i, m := range room.members {
		if !m.view.Left && m.hash.Matches(token) {
			return i, nil
		}
	}
	return 0, errKind(core.Unauthorized, "")
}
func (r *Room) live() error {
	r.maintain(r.now())
	if r.phase == Closed {
		return conflict("Game room closed")
	}
	return nil
}
func (r *Room) activeCount() int {
	n := 0
	for _, m := range r.members {
		if !m.view.Left {
			n++
		}
	}
	return n
}
func (r *Room) allConnected() bool {
	for _, m := range r.members {
		if !m.view.Left && !m.view.Connected {
			return false
		}
	}
	return true
}
func (r *Room) view() View {
	v := View{ID: r.id, Config: r.config, Round: r.round, Generation: r.generation, Phase: r.phase, Paused: r.phase == Playing && !r.allConnected(), Members: make([]MemberView, len(r.members))}
	for i, m := range r.members {
		v.Members[i] = m.view
	}
	return v
}
func (r *Room) View() View                  { r.mu.Lock(); defer r.mu.Unlock(); return r.view() }
func (r *Room) emit(to Target, event Event) { r.tx.send(Notice{to, event}) }
func (r *Room) changed()                    { v := r.view(); r.emit(All, Event{Type: StateEvent, Room: &v}) }
func (r *Room) advance() {
	r.generation++
	for i := range r.members {
		r.members[i].seq = 0
	}
}
func (r *Room) Subscribe() *Subscription { return r.tx.subscribe() }
func (r *Room) SubscribeAndConnect(index int) (*Subscription, uint64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.tx.subscribe()
	id, e := r.connect(index)
	if e != nil {
		s.Close()
		return nil, 0, e
	}
	return s, id, nil
}
func (r *Room) Connect(index int) (uint64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.connect(index)
}
func (r *Room) connect(index int) (uint64, error) {
	if e := r.live(); e != nil {
		return 0, e
	}
	if index < 0 || index >= len(r.members) || r.members[index].view.Left {
		return 0, errKind(core.Unauthorized, "")
	}
	m := &r.members[index]
	if m.view.Connected {
		return 0, conflict("This player is already connected")
	}
	m.connection++
	m.view.Connected = true
	m.disconnected = nil
	id := m.connection
	r.advance()
	r.changed()
	if r.result != nil {
		r.emit(One(index), Event{Type: FinishedEvent, Round: r.round, Generation: r.generation, Result: r.result.clone()})
	}
	return id, nil
}
func (r *Room) Disconnect(index int, connection uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if index < 0 || index >= len(r.members) {
		return
	}
	m := &r.members[index]
	if m.connection != connection || !m.view.Connected {
		return
	}
	m.view.Connected = false
	m.view.Ready = false
	now := r.now()
	m.disconnected = &now
	r.advance()
	r.changed()
}
func (r *Room) depart(index int) {
	m := &r.members[index]
	m.view.Left = true
	m.view.Connected = false
	m.view.Ready = false
	m.view.Rematch = false
	m.disconnected = nil
	r.advance()
	r.changed()
}
func (r *Room) Maintain(now time.Time) { r.mu.Lock(); defer r.mu.Unlock(); r.maintain(now) }
func (r *Room) maintain(now time.Time) {
	if r.phase == Closed {
		return
	}
	if now.Sub(r.created) > time.Hour {
		r.close("Game room expired")
		return
	}
	expired := func(m member) bool { return !m.view.Left && m.disconnected != nil && now.Sub(*m.disconnected) > Grace }
	if expired(r.members[0]) {
		r.close("The host disconnected; create a new game")
		return
	}
	for i := 1; i < len(r.members); i++ {
		if expired(r.members[i]) {
			r.depart(i)
		}
	}
}
func (r *Room) Close(reason string) { r.mu.Lock(); defer r.mu.Unlock(); r.close(reason) }
func (r *Room) close(reason string) {
	if r.phase == Closed {
		return
	}
	r.phase = Closed
	r.invite = nil
	r.emit(All, Event{Type: ClosedEvent, Reason: reason})
	r.changed()
}
func (r *Room) epoch(round, generation uint64) error {
	if round != r.round || generation != r.generation {
		return conflict("Stale game round or connection")
	}
	return nil
}
func (r *Room) playing() error {
	if r.phase != Playing || !r.allConnected() {
		return conflict("Game is not running")
	}
	return nil
}
func host(index int) error {
	if index != 0 {
		return errKind(core.Forbidden, "Only the host may control game state")
	}
	return nil
}
func bounded(v Value, max int) error {
	raw, e := v.MarshalJSON()
	if e != nil {
		return errKind(core.Invalid, e.Error())
	}
	if len(raw) > max {
		return errKind(core.Invalid, "Game payload is too large")
	}
	return nil
}
func (r *Room) packet(index int, c Command, max int) error {
	if e := r.epoch(c.Round, c.Generation); e != nil {
		return e
	}
	if e := r.playing(); e != nil {
		return e
	}
	if e := bounded(c.Data, max); e != nil {
		return e
	}
	if !c.Data.object() || c.Seq <= r.members[index].seq || c.Seq > 9007199254740991 {
		return errKind(core.Invalid, "Invalid game payload or sequence")
	}
	r.members[index].seq = c.Seq
	return nil
}
func (r *Room) Apply(index int, connection uint64, c Command) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if e := r.live(); e != nil {
		return e
	}
	if index < 0 || index >= len(r.members) {
		return errKind(core.Unauthorized, "")
	}
	m := &r.members[index]
	if m.view.Left || !m.view.Connected || m.connection != connection {
		return errKind(core.Unauthorized, "")
	}
	var e error
	if c.Type == Snapshot || c.Type == Input {
		e = m.stream.TakeAt(r.now(), 60, 90, RateLimited)
	} else {
		e = m.control.TakeAt(r.now(), 5, 15, RateLimited)
	}
	if e != nil {
		return e
	}
	switch c.Type {
	case Ping:
		r.emit(One(index), Event{Type: PongEvent})
	case Leave:
		if index == 0 {
			r.close("The host ended the game")
		} else {
			r.emit(One(index), Event{Type: ClosedEvent, Reason: "You left the game"})
			r.depart(index)
		}
	case Ready:
		if r.phase != Lobby {
			return conflict("Ready is only available in the lobby")
		}
		r.members[index].view.Ready = c.Ready
		r.changed()
	case Start:
		if e = host(index); e != nil {
			return e
		}
		if e = r.epoch(c.Round, c.Generation); e != nil {
			return e
		}
		ready := r.phase == Lobby && r.activeCount() >= 2
		for _, m := range r.members {
			if !m.view.Left && (!m.view.Connected || !m.view.Ready) {
				ready = false
			}
		}
		if !ready {
			return conflict("Every player must be connected and ready")
		}
		r.phase = Playing
		r.changed()
	case Snapshot:
		if e = host(index); e != nil {
			return e
		}
		if e = r.packet(index, c, 16384); e != nil {
			return e
		}
		r.emit(Guests, Event{Type: SnapshotEvent, Round: c.Round, Generation: c.Generation, Seq: c.Seq, Data: c.Data})
	case Input:
		if index == 0 {
			return errKind(core.Forbidden, "Only guests relay input")
		}
		if e = r.packet(index, c, 1024); e != nil {
			return e
		}
		r.emit(One(0), Event{Type: InputEvent, Round: c.Round, Generation: c.Generation, Seq: c.Seq, Slot: index, Data: c.Data})
	case Finish:
		if e = host(index); e != nil {
			return e
		}
		if e = r.epoch(c.Round, c.Generation); e != nil {
			return e
		}
		if e = r.playing(); e != nil {
			return e
		}
		if e = bounded(c.Result, 4096); e != nil {
			return e
		}
		r.phase = Finished
		v := c.Result.clone()
		r.result = &v
		r.changed()
		r.emit(All, Event{Type: FinishedEvent, Round: c.Round, Generation: c.Generation, Result: v})
	case Rematch:
		if r.phase != Finished {
			return conflict("Finish the game before requesting a rematch")
		}
		if index != 0 {
			r.members[index].view.Rematch = true
			r.changed()
			return nil
		}
		r.round++
		r.advance()
		r.phase = Lobby
		r.result = nil
		for i := range r.members {
			r.members[i].view.Rematch = false
			r.members[i].view.Ready = false
		}
		r.changed()
	default:
		return errKind(core.Invalid, "Invalid game command")
	}
	return nil
}
