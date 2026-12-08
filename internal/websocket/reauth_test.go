package websocket

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/sessionmodel"
)

type watchedSessions struct {
	mu      sync.Mutex
	session sessionmodel.Session
	err     error
	calls   atomic.Int32
}

func (s *watchedSessions) Get(context.Context, string) (sessionmodel.Session, error) {
	s.calls.Add(1)
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.session, s.err
}
func (s *watchedSessions) setError(e error) { s.mu.Lock(); s.err = e; s.mu.Unlock() }
func reauthFixture(t *testing.T) (TerminalAccess, *fakeAuthenticator, *fakeRoles, *watchedSessions) {
	t.Helper()
	p, a, r, s, _, _ := policyFixture(t)
	watched := &watchedSessions{session: s.session}
	p.config.Sessions = watched
	p.config.CheckResource = func(context.Context, identity.User, sessionmodel.Session) error { return nil }
	access, e := p.Authorize(policyRequest("valid"), "s")
	if e != nil {
		t.Fatal(e)
	}
	return access, a, r, watched
}
func TestTerminalReauthSharesOnePassAndStopsOnLastDetach(t *testing.T) {
	access, a, roles, sessions := reauthFixture(t)
	registry := NewReauthRegistry()
	defer registry.Close()
	one, e := registry.Subscribe(access, 5*time.Millisecond)
	if e != nil {
		t.Fatal(e)
	}
	two, e := registry.Subscribe(access, 5*time.Millisecond)
	if e != nil {
		t.Fatal(e)
	}
	defer one.Close()
	defer two.Close()
	if registry.count() != 1 || !one.Current() || !two.Current() {
		t.Fatal("not one initial pass")
	}
	roles.mu.Lock()
	roles.allowed[auth.Editor] = false
	roles.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	for _, sub := range []*ReauthSubscription{one, two} {
		value, e := sub.Changed(ctx)
		if e != nil || value {
			t.Fatal(value, e)
		}
	}
	if sessions.calls.Load() < 2 || a.calls.Load() < 2 {
		t.Fatal("off-loop lookup absent")
	}
	one.Close()
	if registry.count() != 1 {
		t.Fatal("first detach stopped other subscriber")
	}
	two.Close()
	if registry.count() != 0 {
		t.Fatal("last detach retained registry")
	}
	fresh, e := registry.Subscribe(access, 5*time.Millisecond)
	if e != nil {
		t.Fatal(e)
	}
	defer fresh.Close()
	if !fresh.Current() {
		t.Fatal("fresh watch must initially start true; socket keeps own narrowed state")
	}
}
func TestTerminalReauthIndeterminateRetriesThenRevokesViewerOnly(t *testing.T) {
	access, a, _, sessions := reauthFixture(t)
	registry := NewReauthRegistry()
	defer registry.Close()
	sub, e := registry.Subscribe(access, 5*time.Millisecond)
	if e != nil {
		t.Fatal(e)
	}
	defer sub.Close()
	sessions.setError(core.Error{Kind: core.Internal, Detail: "busy"})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	_, e = sub.Changed(ctx)
	cancel()
	if !errors.Is(e, context.DeadlineExceeded) || !sub.Current() {
		t.Fatal("transient session error revoked", e)
	}
	sessions.setError(nil)
	a.setError(core.Error{Kind: core.Internal, Detail: "busy"})
	ctx, cancel = context.WithTimeout(context.Background(), 30*time.Millisecond)
	_, e = sub.Changed(ctx)
	cancel()
	if !errors.Is(e, context.DeadlineExceeded) || !sub.Current() {
		t.Fatal("transient auth error revoked", e)
	}
	a.setError(core.Error{Kind: core.Unauthorized})
	ctx, cancel = context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, e = sub.Changed(ctx)
	if !errors.Is(e, ErrReauthClosed) || registry.count() != 0 {
		t.Fatal("definite revocation retained watcher", e)
	}
	if sessions.session.ID != "s" || sessions.session.CreatedBy != "person" {
		t.Fatal("reauth mutated owner session")
	}
}
func TestTerminalReauthDistinctCadenceAndSessionKeys(t *testing.T) {
	access, _, _, _ := reauthFixture(t)
	registry := NewReauthRegistry()
	defer registry.Close()
	a, e := registry.Subscribe(access, time.Hour)
	if e != nil {
		t.Fatal(e)
	}
	defer a.Close()
	b, e := registry.Subscribe(access, 2*time.Hour)
	if e != nil {
		t.Fatal(e)
	}
	defer b.Close()
	other := access
	other.Session.ID = "other"
	c, e := registry.Subscribe(other, time.Hour)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	if registry.count() != 3 {
		t.Fatal("distinct source keys merged")
	}
}

func TestTerminalReauthClosedSubscriberWakesWithoutClosingPeer(t *testing.T) {
	access, _, _, _ := reauthFixture(t)
	registry := NewReauthRegistry()
	defer registry.Close()
	one, e := registry.Subscribe(access, time.Hour)
	if e != nil {
		t.Fatal(e)
	}
	defer one.Close()
	two, e := registry.Subscribe(access, time.Hour)
	if e != nil {
		t.Fatal(e)
	}
	defer two.Close()
	done := make(chan error, 1)
	started := make(chan struct{})
	go func() { close(started); _, e := one.Changed(context.Background()); done <- e }()
	<-started
	// Let the waiter enter its long-lived watch before detaching this viewer.
	time.Sleep(5 * time.Millisecond)
	one.Close()
	select {
	case e := <-done:
		if !errors.Is(e, ErrReauthClosed) {
			t.Fatal(e)
		}
	case <-time.After(100 * time.Millisecond):
		t.Fatal("detached subscriber left waiter blocked")
	}
	if registry.count() != 1 || !two.Current() {
		t.Fatal("one viewer closing affected peer")
	}
}

type blockedOldPoll struct {
	session          sessionmodel.Session
	calls            atomic.Int32
	entered, release chan struct{}
}

func (s *blockedOldPoll) Get(context.Context, string) (sessionmodel.Session, error) {
	if s.calls.Add(1) == 2 {
		close(s.entered)
		<-s.release
	}
	return s.session, nil
}
func TestTerminalReauthStalePassCannotRemoveReplacement(t *testing.T) {
	access, _, _, sessions := reauthFixture(t)
	blocked := &blockedOldPoll{session: sessions.session, entered: make(chan struct{}), release: make(chan struct{})}
	access.policy.config.Sessions = blocked
	registry := NewReauthRegistry()
	var release sync.Once
	defer func() { release.Do(func() { close(blocked.release) }); registry.Close() }()
	one, e := registry.Subscribe(access, 5*time.Millisecond)
	if e != nil {
		t.Fatal(e)
	}
	defer one.Close()
	select {
	case <-blocked.entered:
	case <-time.After(time.Second):
		t.Fatal("old poll not started")
	}
	one.Close()
	fresh, e := registry.Subscribe(access, 5*time.Millisecond)
	if e != nil {
		t.Fatal(e)
	}
	defer fresh.Close()
	release.Do(func() { close(blocked.release) })
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	_, e = fresh.Changed(ctx)
	if !errors.Is(e, context.DeadlineExceeded) || registry.count() != 1 {
		t.Fatal("stale generation removed replacement", e)
	}
}
func TestTerminalVerdictRelayKeepsLatestWhileSocketBusy(t *testing.T) {
	ch := make(chan terminalWatch, 1)
	publishTerminalWatch(ch, terminalWatch{allowed: false})
	publishTerminalWatch(ch, terminalWatch{allowed: true})
	if v := <-ch; !v.allowed || v.err != nil {
		t.Fatal("stale intermediate verdict latched", v)
	}
	publishTerminalWatch(ch, terminalWatch{allowed: true})
	publishTerminalWatch(ch, terminalWatch{err: ErrReauthClosed})
	if v := <-ch; v.err != ErrReauthClosed {
		t.Fatal("definitive revocation lost", v)
	}
}
