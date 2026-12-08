package session

import (
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/rooms/capability"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/google/uuid"
)

const (
	RoomTTL     = 8 * time.Hour
	InviteTTL   = 10 * time.Minute
	PendingTTL  = 2 * time.Minute
	Grace       = 30 * time.Second
	RateLimited = "Too many events; retry shortly"
)

type Options struct{ Now func() time.Time }
type Registry struct {
	mu    sync.Mutex
	rooms map[string]*Room
	now   func() time.Time
}
type member struct {
	view                                          MemberView
	hash                                          capability.Digest
	joined                                        time.Time
	disconnected                                  *time.Time
	heartbeat                                     time.Time
	presentUntil                                  *time.Time
	chatRate, actionRate, annotationRate, iceRate capability.Bucket
	pointerAt                                     *time.Time
	terminalActive                                bool
}
type invite struct {
	role    Role
	created time.Time
}
type Room struct {
	mu                                  sync.Mutex
	id, session, owner, title, provider string
	spawnSeq                            uint64
	host, driver                        string
	grantEpoch                          uint64
	created, expires                    time.Time
	members                             map[string]*member
	invites                             map[capability.Digest]invite
	messages                            []Message
	nextMessage                         uint64
	presentations                       []Presentation
	grants                              []Grant
	marks                               []Annotation
	annotationsEnabled                  bool
	audioEpoch, audioEnforcedEpoch      uint64
	audioPendingSince                   *time.Time
	signal                              *notices
	capture                             *captureState
	ended                               bool
	now                                 func() time.Time
}

func NewRegistry(options ...Options) *Registry {
	now := time.Now
	if len(options) > 0 && options[0].Now != nil {
		now = options[0].Now
	}
	return &Registry{rooms: map[string]*Room{}, now: now}
}
func invalid(s string) error   { return core.Error{Kind: core.Invalid, Detail: s} }
func forbidden(s string) error { return core.Error{Kind: core.Forbidden, Detail: s} }
func conflict(s string) error  { return core.Error{Kind: core.Conflict, Detail: s} }
func trim(s string) string     { return strings.TrimSpace(s) }
func unauthorized() error      { return core.Error{Kind: core.Unauthorized} }
func displayName(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 120 || strings.IndexFunc(s, unicode.IsControl) >= 0 {
		return "", invalid("Name must contain 1–120 bytes without control characters")
	}
	return s, nil
}
func newMember(now time.Time, name string, role Role, hash capability.Digest, admission Admission) *member {
	return &member{view: MemberView{ID: uuid.NewString(), Name: name, Role: role, Admission: admission, Muted: true, PresenterAllowed: role == Host}, hash: hash, joined: now, disconnected: &now, heartbeat: now, chatRate: capability.NewBucket(now, 10), actionRate: capability.NewBucket(now, 80), annotationRate: capability.NewBucket(now, 48), iceRate: capability.NewBucket(now, 2)}
}
func (m *member) valid(now time.Time) bool {
	if m.view.Admission == Pending {
		return now.Sub(m.joined) < PendingTTL
	}
	return m.disconnected == nil || now.Sub(*m.disconnected) < Grace
}
func (r *Registry) Create(session, owner, name, title, provider string) (Credential, error) {
	name, err := displayName(name)
	if err != nil {
		return Credential{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for id, room := range r.rooms {
		if room.mu.TryLock() {
			ended := room.ended
			room.mu.Unlock()
			if ended {
				delete(r.rooms, id)
			}
		}
	}
	if len(r.rooms) >= 32 {
		return Credential{}, core.Error{Kind: core.Conflict, Detail: "Maximum active rooms reached"}
	}
	for _, room := range r.rooms {
		room.mu.Lock()
		same := room.session == session
		room.mu.Unlock()
		if same {
			return Credential{}, core.Error{Kind: core.Conflict, Detail: "Session already has a room"}
		}
	}
	token, hash, err := capability.Issue()
	if err != nil {
		return Credential{}, err
	}
	now := r.now()
	host := newMember(now, name, Host, hash, Admitted)
	id := uuid.NewString()
	room := &Room{id: id, session: session, owner: owner, title: title, provider: provider, host: host.view.ID, driver: host.view.ID, created: now, expires: now.Add(RoomTTL), members: map[string]*member{host.view.ID: host}, invites: map[capability.Digest]invite{}, messages: []Message{}, presentations: []Presentation{}, grants: []Grant{}, marks: []Annotation{}, annotationsEnabled: true, signal: newNotices(), now: r.now}
	r.rooms[id] = room
	return Credential{id, host.view.ID, token}, nil
}
func (r *Registry) Get(id string) (*Room, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	room := r.rooms[id]
	if room == nil {
		return nil, unauthorized()
	}
	return room, nil
}
func (r *Registry) All() []*Room {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*Room, 0, len(r.rooms))
	for _, room := range r.rooms {
		out = append(out, room)
	}
	return out
}
func (r *Registry) Forget(id string) { r.mu.Lock(); delete(r.rooms, id); r.mu.Unlock() }
func (r *Registry) Invite(id, owner string, role Role) (string, error) {
	room, err := r.Get(id)
	if err != nil {
		return "", err
	}
	room.mu.Lock()
	defer room.mu.Unlock()
	if err := room.live(); err != nil {
		return "", err
	}
	if room.owner != owner {
		return "", forbidden("Only the session owner can invite")
	}
	if role == Host {
		return "", invalid("Invitations cannot grant host")
	}
	now := room.now()
	for hash, i := range room.invites {
		if now.Sub(i.created) >= InviteTTL {
			delete(room.invites, hash)
		}
	}
	if len(room.invites) >= 8 {
		return "", core.Error{Kind: core.Conflict, Detail: "Too many outstanding invitations"}
	}
	token, hash, err := capability.Issue()
	if err != nil {
		return "", err
	}
	room.invites[hash] = invite{role, now}
	return token, nil
}
func (r *Registry) Join(id, token, name string) (Credential, error) {
	name, err := displayName(name)
	if err != nil {
		return Credential{}, err
	}
	if !capability.WellFormed(token) {
		return Credential{}, unauthorized()
	}
	room, err := r.Get(id)
	if err != nil {
		return Credential{}, err
	}
	room.mu.Lock()
	defer room.mu.Unlock()
	if err := room.live(); err != nil {
		return Credential{}, err
	}
	now := room.now()
	for id, m := range room.members {
		if !m.valid(now) {
			delete(room.members, id)
		}
	}
	if room.admittedCount() >= 4 {
		return Credential{}, core.Error{Kind: core.Conflict, Detail: "Room is full"}
	}
	pending := 0
	for _, m := range room.members {
		if m.view.Admission == Pending {
			pending++
		}
	}
	if pending >= 8 {
		return Credential{}, core.Error{Kind: core.Conflict, Detail: "Too many pending joins"}
	}
	hash := capability.Of(token)
	inv, ok := room.invites[hash]
	if !ok || now.Sub(inv.created) >= InviteTTL {
		return Credential{}, unauthorized()
	}
	delete(room.invites, hash)
	secret, digest, err := capability.Issue()
	if err != nil {
		return Credential{}, err
	}
	m := newMember(now, name, inv.role, digest, Pending)
	room.members[m.view.ID] = m
	room.changed()
	return Credential{id, m.view.ID, secret}, nil
}
func (r *Registry) Authenticate(id, token string) (string, error) {
	if !capability.WellFormed(token) {
		return "", unauthorized()
	}
	room, err := r.Get(id)
	if err != nil {
		return "", err
	}
	room.mu.Lock()
	defer room.mu.Unlock()
	if err := room.live(); err != nil {
		return "", err
	}
	digest := capability.Of(token)
	for id, m := range room.members {
		if m.valid(room.now()) && m.hash.Equal(digest) {
			return id, nil
		}
	}
	return "", unauthorized()
}
func (r *Registry) Admit(id, host, member string, role Role) error {
	room, err := r.Get(id)
	if err != nil {
		return err
	}
	room.mu.Lock()
	defer room.mu.Unlock()
	if err := room.admit(host, member, role); err != nil {
		return err
	}
	room.changed()
	return nil
}
func (r *Registry) Snapshot(id, member string) (Snapshot, error) {
	room, err := r.Get(id)
	if err != nil {
		return Snapshot{}, err
	}
	return room.Snapshot(member)
}
func (r *Room) live() error {
	if r.ended || r.now().Sub(r.created) >= RoomTTL {
		return unauthorized()
	}
	return nil
}
func (r *Room) member(id string) (*member, error) {
	if err := r.live(); err != nil {
		return nil, err
	}
	m := r.members[id]
	if m == nil || !m.valid(r.now()) {
		return nil, unauthorized()
	}
	return m, nil
}
func (r *Room) admitted(id string) (*member, error) {
	m, err := r.member(id)
	if err != nil {
		return nil, err
	}
	if m.view.Admission != Admitted {
		return nil, forbidden("Waiting for admission")
	}
	return m, nil
}
func (r *Room) requireHost(id string) error {
	if _, err := r.admitted(id); err != nil {
		return err
	}
	if r.host != id {
		return forbidden("Only the host can do that")
	}
	return nil
}
func (r *Room) admittedCount() int {
	n := 0
	for _, m := range r.members {
		if m.view.Admission == Admitted {
			n++
		}
	}
	return n
}
func (r *Room) admit(host, id string, role Role) error {
	if err := r.requireHost(host); err != nil {
		return err
	}
	m, err := r.member(id)
	if err != nil {
		return err
	}
	if m.view.Admission != Pending {
		return invalid("Member is not waiting")
	}
	if role == Host || m.view.Role == Viewer && role == Editor {
		return forbidden("Admission cannot exceed invitation access")
	}
	if r.admittedCount() >= 4 {
		return core.Error{Kind: core.Conflict, Detail: "Room is full"}
	}
	m.view.Admission = Admitted
	m.view.Role = role
	if !m.view.Connected {
		now := r.now()
		m.disconnected = &now
	}
	r.recapInterrupt("A participant was admitted", false)
	return nil
}
func (r *Room) changed()                 { r.signal.send(Notice{State: true}) }
func (r *Room) Subscribe() *Subscription { return r.signal.subscribe() }
func (r *Room) Snapshot(id string) (Snapshot, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.snapshot(id)
}
func (r *Room) snapshot(id string) (Snapshot, error) {
	m, err := r.member(id)
	if err != nil {
		return Snapshot{}, err
	}
	s := Snapshot{RoomID: r.id, MemberID: id, Admission: m.view.Admission}
	if m.view.Admission != Admitted {
		return s, nil
	}
	ptr := func(s string) *string { return &s }
	s.SessionID = ptr(r.session)
	s.SessionTitle = ptr(r.title)
	s.Provider = ptr(r.provider)
	s.HostMemberID = ptr(r.host)
	s.DriverMemberID = ptr(r.driver)
	epoch := r.grantEpoch
	s.GrantEpoch = &epoch
	expires, _ := chronotime.FromTime(r.expires)
	s.ExpiresAt = ptr(expires.RFC3339())
	members := []MemberView{}
	for _, m := range r.members {
		if m.valid(r.now()) && (id == r.host || m.view.Admission == Admitted) {
			members = append(members, m.view)
		}
	}
	sort.Slice(members, func(i, j int) bool { return members[i].ID < members[j].ID })
	s.Members = &members
	messages := slices.Clone(r.messages)
	s.Messages = &messages
	presentations := slices.Clone(r.presentations)
	s.Presentations = &presentations
	grants := slices.Clone(r.grants)
	s.AnnotationGrants = &grants
	marks := []Annotation{}
	for _, m := range r.marks {
		expiry, err := chronotime.ParseRFC3339(m.ExpiresAt)
		now, _ := chronotime.FromTime(r.now())
		if err == nil && expiry.After(now) {
			m.Points = slices.Clone(m.Points)
			marks = append(marks, m)
		}
	}
	s.Annotations = &marks
	enabled := r.annotationsEnabled
	s.AnnotationsEnabled = &enabled
	audio, enforced := r.audioEpoch, r.audioEnforcedEpoch
	s.AudioEpoch = &audio
	s.AudioEnforcedEpoch = &enforced
	if r.capture != nil {
		view := cloneCapture(r.capture.view)
		s.Recap = &view
	}
	return s, nil
}
func (r *Room) Connect(id string) (uint64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.connect(id)
}
func (r *Room) connect(id string) (uint64, error) {
	m, err := r.member(id)
	if err != nil {
		return 0, err
	}
	r.withdrawMedia(id)
	m.view.Generation++
	m.terminalActive = false
	m.view.Connected = true
	m.heartbeat = r.now()
	m.disconnected = nil
	if m.view.Admission == Admitted {
		r.recapInterrupt("A participant connected", false)
	}
	return m.view.Generation, nil
}
func (r *Room) Connected(id string, generation uint64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.connected(id, generation)
}
func (r *Room) connected(id string, generation uint64) error {
	m, err := r.member(id)
	if err != nil {
		return err
	}
	if !m.view.Connected || m.view.Generation != generation {
		return unauthorized()
	}
	return nil
}
func (r *Room) Disconnect(id string, generation uint64) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.disconnect(id, generation)
}
func (r *Room) disconnect(id string, generation uint64) bool {
	if r.connected(id, generation) != nil {
		return false
	}
	r.withdrawMedia(id)
	m := r.members[id]
	m.view.Connected = false
	now := r.now()
	m.disconnected = &now
	reclaim := id == r.driver || id == r.host
	if reclaim {
		r.driver = r.host
	}
	if m.view.Admission == Admitted {
		r.recapInterrupt("A participant disconnected", false)
	}
	return reclaim
}
func (r *Room) withdrawMedia(id string) {
	r.audioChanged()
	sources := []string{}
	for _, p := range r.presentations {
		if p.MemberID == id {
			sources = append(sources, p.ID)
		}
	}
	for _, source := range sources {
		r.stopSource(source)
	}
	r.marks = slices.DeleteFunc(r.marks, func(m Annotation) bool { return m.MemberID == id })
	for i := range r.grants {
		g := &r.grants[i]
		if g.MemberID == id {
			g.Allowed = false
			g.Requested = false
			g.Epoch++
		}
	}
	if m := r.members[id]; m != nil {
		m.view.ControlRequested = false
		m.view.AudioJoined = false
		m.view.Muted = true
		m.view.PresenterAllowed = false
		m.view.PresenterRequested = false
		m.presentUntil = nil
	}
	if id == r.host {
		r.presentations = []Presentation{}
		r.grants = []Grant{}
		r.marks = []Annotation{}
		for _, m := range r.members {
			m.view.AudioJoined = false
			m.view.Muted = true
			m.view.PresenterAllowed = false
			m.view.PresenterRequested = false
			m.presentUntil = nil
		}
	}
}
func (r *Room) stopSource(id string) {
	for _, p := range r.presentations {
		if p.ID == id {
			r.recordPresentation("stop", p)
			break
		}
	}
	r.presentations = slices.DeleteFunc(r.presentations, func(p Presentation) bool { return p.ID == id })
	r.grants = slices.DeleteFunc(r.grants, func(g Grant) bool { return g.SourceID == id })
	r.marks = slices.DeleteFunc(r.marks, func(m Annotation) bool { return m.SourceID == id })
}
func (r *Room) audioChanged() { r.audioEpoch++; now := r.now(); r.audioPendingSince = &now }
