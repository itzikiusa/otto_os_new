//go:build darwin || linux

package sessionmanager

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"otto/internal/codexapp"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/pty"
	"otto/internal/sessionmodel"
	"otto/internal/sessionnetwork"
)

const nativeStartupTimeout = 10 * time.Second

func (m *Manager) nativeProviderCommand(cwd string) (pty.CommandSpec, error) {
	if m.providers == nil {
		return pty.CommandSpec{}, failure(core.Internal, "provider registry is not configured")
	}
	built, err := m.providers.BuildNativeCodexSpec(cwd)
	if err != nil {
		return pty.CommandSpec{}, err
	}
	return pty.CommandSpec{Program: built.Program, Args: built.Args, CWD: built.Cwd, Env: built.Env}, nil
}

// Called under the existing lifecycle lock and spawn-gate read lease. The
// request owns only startup cancellation; the accepted slot owns the lifetime.
func (m *Manager) startNative(ctx context.Context, row sessionmodel.Session, s *sessionState, spec pty.CommandSpec, network *sessionnetwork.Prepared, profiles ...*nativeExperimentalProfile) error {
	var experimental *nativeExperimentalProfile
	if len(profiles) > 0 {
		experimental = profiles[0]
	}
	if experimental != nil {
		if e := m.validateNativeExperimental(ctx, experimental); e != nil {
			return e
		}
	}
	prepared, err := pty.PrepareStdio(spec)
	if err != nil {
		return err
	}
	home := ""
	for _, kv := range prepared.Env {
		if strings.HasPrefix(kv, "CODEX_HOME=") {
			home = strings.TrimPrefix(kv, "CODEX_HOME=")
		}
	}
	if home == "" {
		for _, kv := range prepared.Env {
			if strings.HasPrefix(kv, "HOME=") {
				home = filepath.Join(strings.TrimPrefix(kv, "HOME="), ".codex")
			}
		}
	}
	accountID := stringField(metadata(row.Meta), "account_id")
	epoch, err := m.repo.ReserveNativeGeneration(ctx, row.ID, accountID, home)
	if err != nil {
		return err
	}
	owner, cancel := context.WithCancelCause(context.Background())
	requestDone := make(chan struct{})
	stopRequest := context.AfterFunc(ctx, func() { defer close(requestDone); cancel(ctx.Err()) })
	timerDone := make(chan struct{})
	timer := time.AfterFunc(nativeStartupTimeout, func() { defer close(timerDone); cancel(context.DeadlineExceeded) })
	stopStartup := func() {
		if !stopRequest() {
			<-requestDone
		}
		if !timer.Stop() {
			<-timerDone
		}
	}
	version := m.options.NativeClientVersion
	if version == "" {
		version = "development"
	}
	client, err := codexapp.Open(owner, codexapp.Options{Program: prepared.Program, Args: prepared.Args, Dir: prepared.Dir, Env: prepared.Env, ClientName: "otto", ClientVersion: version, ExperimentalAPI: experimental != nil})
	stopStartup()
	fail := func(cause error) error {
		cancel(cause)
		if client != nil {
			_ = client.Close()
		}
		if e := ctx.Err(); e != nil {
			return e
		}
		if e := context.Cause(owner); e != nil {
			return e
		}
		return cause
	}
	if err != nil {
		return fail(err)
	}
	if err = ctx.Err(); err != nil {
		return fail(err)
	}
	if err = owner.Err(); err != nil {
		return fail(context.Cause(owner))
	}
	if err = m.refuse(); err != nil {
		return fail(err)
	}
	m.mu.Lock()
	if m.sessions[row.ID] != s || s.removed || s.handle != nil || s.native != nil {
		m.mu.Unlock()
		return fail(failure(core.Conflict, "native session generation changed during startup"))
	}
	select {
	case <-client.Done():
		m.mu.Unlock()
		return fail(client.Wait())
	default:
	}
	s.nativeEpoch = epoch
	g := &nativeGeneration{client: client, epoch: epoch, cancel: cancel, observerDone: make(chan struct{}), accountID: accountID, providerHome: home, experimental: experimental, requests: make(map[string]*nativePendingRequest)}
	g.afterClose = func() {
		_ = m.withNativeWriter(context.Background(), func(ctx context.Context) error {
			if m.sessions[row.ID] == s && !s.removed && s.native == nil {
				return m.repo.DisconnectNative(ctx, row.ID, g.epoch, false)
			}
			return nil
		})
	}
	watch, stopWatch := context.WithCancel(context.Background())
	if m.nativeObservers == nil {
		m.nativeObservers = make(map[*nativeGeneration]context.CancelFunc)
	}
	m.nativeObservers[g] = stopWatch
	s.native = g
	s.touched = time.Now()
	m.observerTasks.Add(1)
	m.publishGridLocked(s)
	m.mu.Unlock()
	m.networksRuntime().Activate(row.ID, network, client.Done())
	go m.observeNative(watch, stopWatch, row, s, g, client)
	return nil
}

func (m *Manager) observeNative(ctx context.Context, stop context.CancelFunc, row sessionmodel.Session, s *sessionState, g *nativeGeneration, client *codexapp.Client) {
	defer m.observerTasks.Done()
	defer close(g.observerDone)
	defer stop()
	defer g.cancel(context.Canceled)
	defer func() { m.mu.Lock(); delete(m.nativeObservers, g); m.mu.Unlock() }()
	for {
		select {
		case <-ctx.Done():
			_ = client.Close()
			return
		case message, ok := <-client.Incoming():
			if !ok {
				goto settled
			}
			var reduceError error
			if len(message.ID) != 0 {
				reduceError = m.acceptNativeRequest(ctx, row, s, g, message)
			} else {
				reduceError = m.reduceNativeMessage(ctx, row, s, g, message)
			}
			if reduceError != nil {
				_ = m.withNativeWriter(ctx, func(ctx context.Context) error {
					if m.sessions[row.ID] == s && s.native == g && s.nativeEpoch == g.epoch {
						return m.repo.DisconnectNative(ctx, row.ID, g.epoch, true)
					}
					return nil
				})
				// Unsupported or malformed native requests fail closed.
				// No request is implicitly answered or approved.
				_ = client.Close()
			}
		}
	}
settled:
	<-client.Done()
	if err := s.lifecycle.lockContext(ctx); err != nil {
		return
	}
	defer s.lifecycle.Unlock()
	m.mu.Lock()
	owned := m.sessions[row.ID] == s && !s.removed && s.native == g && s.nativeEpoch == g.epoch
	if owned {
		m.detachNativeLocked(s)
		m.publishGridLocked(s)
	}
	m.mu.Unlock()
	if !owned || ctx.Err() != nil {
		return
	}
	settlement := context.WithoutCancel(ctx)
	_ = m.repo.DisconnectNative(settlement, row.ID, g.epoch, false)
	m.networksRuntime().Clear(row.ID)
	m.retireCredentials(settlement, row)
	if err := m.repo.UpdateStatus(settlement, row.ID, sessionmodel.Exited); err == nil {
		m.publish(events.SessionStatus{SessionID: row.ID, WorkspaceID: row.WorkspaceID, Status: sessionmodel.Exited})
	}
}
