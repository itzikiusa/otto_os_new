package session

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"otto/internal/audit"
	"otto/internal/chronotime"
	"otto/internal/rooms/session/recap"
	"otto/internal/secrets"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/settings"
	"otto/internal/state"
	"strings"
	"sync"
	"time"
)

type ServiceOptions struct {
	Store            *state.Store
	Manager          *sessionmanager.Manager
	Registry         *Registry
	Secrets          secrets.SecretStore
	DataDir, BaseURL string
	OCRExecutable    string
	ArchiveIndex     recap.JournalProjector
}
type Service struct {
	store            *state.Store
	manager          *sessionmanager.Manager
	registry         *Registry
	ice              *ICE
	audit            *audit.AuditRepo
	dataDir          string
	ocrExecutable    string
	archiveIndex     recap.JournalProjector
	ctx              context.Context
	cancel           context.CancelFunc
	mu               sync.Mutex
	closed           bool
	wg               sync.WaitGroup
	done             chan struct{}
	maintainInterval time.Duration
	archivesMu       sync.Mutex
	archives         *recap.Store
	captures         map[*captureState]struct{}
}

func NewService(o ServiceOptions) (*Service, error) {
	if o.Store == nil || o.Store.Reader == nil || o.Store.Writer == nil || o.Manager == nil || o.Registry == nil || o.Secrets == nil || strings.TrimSpace(o.DataDir) == "" || o.BaseURL == "" {
		return nil, errors.New("session rooms require actual state, manager, registry, secrets and explicit host paths")
	}
	ice, err := NewICE(ICEOptions{Settings: settings.New(o.Store), Secrets: o.Secrets, BaseURL: o.BaseURL})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Service{store: o.Store, manager: o.Manager, registry: o.Registry, ice: ice, audit: audit.New(o.Store), dataDir: o.DataDir, ocrExecutable: o.OCRExecutable, archiveIndex: o.ArchiveIndex, ctx: ctx, cancel: cancel, done: make(chan struct{}), maintainInterval: time.Second, captures: map[*captureState]struct{}{}}, nil
}
func (s *Service) Registry() *Registry              { return s.registry }
func (s *Service) ICE() *ICE                        { return s.ice }
func (s *Service) Manager() *sessionmanager.Manager { return s.manager }
func (s *Service) admitOperation(parent context.Context) (context.Context, func(), error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, nil, conflict("Session rooms closed")
	}
	s.wg.Add(1)
	s.mu.Unlock()
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	stop := context.AfterFunc(s.ctx, func() { cancel(); close(done) })
	var once sync.Once
	release := func() {
		once.Do(func() {
			if !stop() {
				<-done
			}
			cancel()
			s.wg.Done()
		})
	}
	return ctx, release, nil
}
func (s *Service) Close(ctx context.Context) error {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		s.cancel()
		go func() {
			s.wg.Wait()
			for _, room := range s.registry.All() {
				room.mu.Lock()
				if !room.ended {
					s.endRoom(context.WithoutCancel(s.ctx), room, "Session sharing ended")
				}
				id := room.id
				room.mu.Unlock()
				s.registry.Forget(id)
			}
			s.mu.Lock()
			captures := make([]*captureState, 0, len(s.captures))
			for c := range s.captures {
				captures = append(captures, c)
			}
			s.mu.Unlock()
			for _, c := range captures {
				c.close()
			}
			for _, c := range captures {
				<-c.done
			}
			s.archivesMu.Lock()
			archives := s.archives
			s.archivesMu.Unlock()
			if archives != nil {
				_ = archives.Close(context.Background())
			}
			close(s.done)
		}()
	}
	done := s.done
	s.mu.Unlock()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-done:
		return nil
	}
}
func (s *Service) auditEntry(ctx context.Context, room string, user, member *string, action string) {
	var detail *json.RawMessage
	if member != nil {
		raw, _ := json.Marshal(map[string]string{"member_id": *member})
		v := json.RawMessage(raw)
		detail = &v
	}
	if _, err := s.audit.Insert(ctx, audit.NewAuditEntry{UserID: user, Action: "room." + action, Target: &room, Detail: detail}); err != nil {
		slog.Warn("room audit insert failed", "action", action, "error", err)
	}
}
func (s *Service) syncAuthority(room *Room) error {
	authority := s.manager.RoomAuthoritySnapshot(room.session)
	if authority == nil || authority.RoomID != room.id {
		return unauthorized()
	}
	room.driver = room.host
	if authority.Driver != nil {
		room.driver = *authority.Driver
	}
	room.grantEpoch = authority.Epoch
	return nil
}
func (s *Service) endRoom(ctx context.Context, room *Room, reason string) {
	s.manager.EndRoomAuthority(room.session, room.id)
	room.end(reason)
	if room.capture != nil {
		room.capture.close()
	}
	s.auditEntry(ctx, room.id, nil, nil, "closed")
}
func (s *Service) effect(ctx context.Context, room *Room, e Effect) error {
	switch e.Kind {
	case NoEffect:
	case DriverEffect:
		epoch, err := s.manager.SetRoomDriver(ctx, room.session, room.id, e.Driver)
		if err != nil {
			return err
		}
		room.grantEpoch = epoch
	case EndEffect:
		s.endRoom(ctx, room, "The host ended the room")
		return nil
	default:
		return invalid("Invalid room authority effect")
	}
	return s.syncAuthority(room)
}

func (s *Service) Open(parent context.Context, row sessionmodel.Session, actor, name string) (Credential, error) {
	ctx, release, err := s.admitOperation(parent)
	if err != nil {
		return Credential{}, err
	}
	defer release()
	if err := Eligible(row); err != nil {
		return Credential{}, err
	}
	handle := s.manager.LiveHandle(row.ID)
	if handle == nil || handle.HasExited() {
		return Credential{}, conflict("Start the local session before opening a room")
	}
	credential, err := s.registry.Create(row.ID, row.CreatedBy, name, row.Title, row.Provider)
	if err != nil {
		return Credential{}, err
	}
	if err := s.manager.BeginRoomAuthority(ctx, row.ID, credential.RoomID, row.CreatedBy, credential.MemberID); err != nil {
		s.registry.Forget(credential.RoomID)
		return Credential{}, err
	}
	room, err := s.registry.Get(credential.RoomID)
	if err != nil {
		return Credential{}, err
	}
	room.mu.Lock()
	room.spawnSeq = handle.SpawnSeq()
	err = s.syncAuthority(room)
	room.mu.Unlock()
	if err != nil {
		return Credential{}, err
	}
	s.auditEntry(ctx, room.id, &actor, &credential.MemberID, "create")
	s.startMaintainer(room)
	return credential, nil
}
func (s *Service) List(parent context.Context, owner string) ([]Snapshot, error) {
	ctx, release, err := s.admitOperation(parent)
	if err != nil {
		return nil, err
	}
	defer release()
	_ = ctx
	result := []Snapshot{}
	for _, room := range s.registry.All() {
		room.mu.Lock()
		if room.owner == owner && room.live() == nil {
			if err := s.syncAuthority(room); err != nil {
				room.mu.Unlock()
				return nil, err
			}
			snapshot, err := room.snapshot(room.host)
			room.mu.Unlock()
			if err != nil {
				return nil, err
			}
			result = append(result, snapshot)
		} else {
			room.mu.Unlock()
		}
	}
	return result, nil
}
func (s *Service) End(parent context.Context, id, owner string) error {
	ctx, release, err := s.admitOperation(parent)
	if err != nil {
		return err
	}
	defer release()
	room, err := s.registry.Get(id)
	if err != nil {
		return err
	}
	room.mu.Lock()
	if room.owner != owner {
		room.mu.Unlock()
		return forbidden("Only the room owner can end sharing")
	}
	s.endRoom(ctx, room, "The host ended the room")
	user := room.owner
	room.mu.Unlock()
	s.auditEntry(ctx, id, &user, nil, "end")
	return nil
}

type InviteCredential struct {
	Invite    string `json:"invite"`
	URL       string `json:"url"`
	ExpiresAt string `json:"expires_at"`
}

func (s *Service) Invite(parent context.Context, id, owner, actor string, role Role) (InviteCredential, error) {
	ctx, release, err := s.admitOperation(parent)
	if err != nil {
		return InviteCredential{}, err
	}
	defer release()
	public, err := s.ice.PublicOrigin(ctx)
	if err != nil {
		return InviteCredential{}, err
	}
	token, err := s.registry.Invite(id, owner, role)
	if err != nil {
		return InviteCredential{}, err
	}
	s.auditEntry(ctx, id, &actor, nil, "invite")
	expires, _ := chronotime.FromTime(time.Now().UTC().Add(10 * time.Minute))
	return InviteCredential{Invite: token, URL: public + "/#/room/" + id + "/" + token, ExpiresAt: expires.RFC3339()}, nil
}

type Connection struct {
	Generation uint64
	Notices    *Subscription
	Initial    Snapshot
}

func (s *Service) Connect(parent context.Context, id, member string) (Connection, error) {
	ctx, release, err := s.admitOperation(parent)
	if err != nil {
		return Connection{}, err
	}
	defer release()
	room, err := s.registry.Get(id)
	if err != nil {
		return Connection{}, err
	}
	room.mu.Lock()
	defer room.mu.Unlock()
	generation, err := room.connect(member)
	if err != nil {
		return Connection{}, err
	}
	if _, err := s.manager.FenceRoomConnection(ctx, room.session, room.id, member); err != nil {
		s.endRoom(ctx, room, "Terminal control ended")
		return Connection{}, err
	}
	if err := s.syncAuthority(room); err != nil {
		s.endRoom(ctx, room, "Terminal control ended")
		return Connection{}, err
	}
	notices := room.signal.subscribe()
	room.changed()
	initial, err := room.snapshot(member)
	if err != nil {
		notices.Close()
		return Connection{}, err
	}
	return Connection{generation, notices, initial}, nil
}
func (s *Service) Disconnect(parent context.Context, id, member string, generation uint64) {
	ctx, release, err := s.admitOperation(parent)
	if err != nil {
		return
	}
	defer release()
	room, err := s.registry.Get(id)
	if err != nil {
		return
	}
	room.mu.Lock()
	defer room.mu.Unlock()
	if room.ended {
		return
	}
	if room.disconnect(member, generation) {
		if _, err := s.manager.SetRoomDriver(ctx, room.session, room.id, nil); err != nil {
			s.endRoom(ctx, room, "Terminal control ended")
			return
		}
	}
	_ = s.syncAuthority(room)
	room.changed()
}
func (s *Service) Apply(parent context.Context, id, member string, generation uint64, a Action) (*Event, error) {
	ctx, release, err := s.admitOperation(parent)
	if err != nil {
		return nil, err
	}
	defer release()
	room, err := s.registry.Get(id)
	if err != nil {
		return nil, err
	}
	room.mu.Lock()
	if err := room.connected(member, generation); err != nil {
		room.mu.Unlock()
		return nil, err
	}
	stateChange := a.Type != "heartbeat" && a.Type != "signal" && a.Type != "subscribe" && a.Type != "annotation" && a.Type != "request_ice"
	if a.Type == "audio_applied" {
		stateChange = a.Epoch != room.audioEnforcedEpoch
	}
	effect, err := room.apply(member, a)
	if err == nil {
		err = s.effect(ctx, room, effect)
		if err == nil && stateChange {
			room.changed()
		}
	}
	var user *string
	if member == room.host {
		v := room.owner
		user = &v
	}
	room.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if action, target, ok := AuditAction(a); ok {
		if target == nil {
			target = &member
		}
		s.auditEntry(ctx, id, user, target, action)
	}
	if a.Type == "request_ice" {
		event, iceErr := s.ice.Configuration(ctx, member)
		room.mu.Lock()
		current := room.connected(member, generation) == nil
		_, admittedErr := room.admitted(member)
		room.mu.Unlock()
		if !current || admittedErr != nil {
			return nil, unauthorized()
		}
		if iceErr != nil {
			return nil, iceErr
		}
		return &event, nil
	}
	return nil, nil
}
func AuditAction(a Action) (string, *string, bool) {
	switch a.Type {
	case "admit", "reject", "remove", "role", "grant_control", "mute", "grant_present", "grant_annotation", "revoke_annotation":
		id := a.MemberID
		return a.Type, &id, true
	case "release_control", "start_present", "stop_present", "leave", "end":
		return a.Type, nil, true
	default:
		return "", nil, false
	}
}

func (s *Service) startMaintainer(room *Room) {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		ticker := time.NewTicker(s.maintainInterval)
		defer ticker.Stop()
		for {
			if s.ctx.Err() != nil {
				return
			}
			if !s.maintain(room) {
				return
			}
			select {
			case <-s.ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}
func (s *Service) maintain(room *Room) bool {
	room.mu.Lock()
	if room.ended {
		id := room.id
		room.mu.Unlock()
		s.registry.Forget(id)
		return false
	}
	defer room.mu.Unlock()
	handle := s.manager.LiveHandle(room.session)
	live := handle != nil && !handle.HasExited() && handle.SpawnSeq() == room.spawnSeq
	host := room.members[room.host]
	hostExpired := host == nil || host.disconnected != nil && room.now().Sub(*host.disconnected) >= Grace
	if !live || room.live() != nil || hostExpired {
		reason := "Session sharing ended"
		if hostExpired {
			reason = "Host disconnected"
		}
		s.endRoom(s.ctx, room, reason)
		return true
	}
	changed, reclaim := room.sweep(room.now())
	if reclaim {
		if _, err := s.manager.SetRoomDriver(s.ctx, room.session, room.id, nil); err != nil {
			s.endRoom(s.ctx, room, "Terminal control ended")
			return true
		}
	}
	changed = room.settleAudio() || changed
	previous := room.grantEpoch
	if s.syncAuthority(room) != nil {
		s.endRoom(s.ctx, room, "Terminal control ended")
		return true
	}
	if changed || previous != room.grantEpoch {
		room.changed()
	}
	return true
}
