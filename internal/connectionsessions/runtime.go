// Package connectionsessions adapts saved connection and cloud command opens
// to the actual session manager. It never simulates a successful remote login.
package connectionsessions

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/connectioncmd"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/pty"
	"otto/internal/resourceaccess"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sshplan"
	"otto/internal/state"
	"otto/internal/workspaces"
)

const FirstCommandDelay = 1500 * time.Millisecond

type Options struct {
	// Terminal resolves current SHELL and the user's own SSH config for each
	// saved open. Host composition owns environment/filesystem discovery.
	Terminal func() sshplan.TerminalOptions
	Logger   *slog.Logger
}
type Runtime struct {
	ctx        context.Context
	cancel     context.CancelFunc
	manager    *sessionmanager.Manager
	workspaces *workspaces.Repo
	users      *identity.Repo
	roles      *access.RoleChecker
	resources  *resourceaccess.Checker
	options    Options
	mu         sync.Mutex
	closed     bool
	workers    sync.WaitGroup
}

func New(parent context.Context, store *state.Store, manager *sessionmanager.Manager, options Options) (*Runtime, error) {
	if parent == nil || store == nil || manager == nil || options.Terminal == nil {
		return nil, fmt.Errorf("connection sessions require daemon lifetime, state, actual manager and terminal options")
	}
	if options.Logger == nil {
		options.Logger = slog.Default()
	}
	ctx, cancel := context.WithCancel(parent)
	return &Runtime{ctx: ctx, cancel: cancel, manager: manager, workspaces: workspaces.New(store), users: identity.New(store), roles: access.NewRoleChecker(store), resources: resourceaccess.New(store), options: options}, nil
}
func (r *Runtime) admit(caller context.Context) (context.Context, func(), error) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil, nil, core.Error{Kind: core.Conflict, Detail: "connection session runtime is closed"}
	}
	if e := r.ctx.Err(); e != nil {
		r.mu.Unlock()
		return nil, nil, e
	}
	r.workers.Add(1)
	r.mu.Unlock()
	ctx, cancel := context.WithCancel(caller)
	stop := context.AfterFunc(r.ctx, cancel)
	done := func() { stop(); cancel(); r.workers.Done() }
	return ctx, done, nil
}

// Close cancels first-command delays and active admitted opens, then joins all
// work before the owner closes the manager or its borrowed state repositories.
func (r *Runtime) Close() { r.mu.Lock(); r.closed = true; r.mu.Unlock(); r.cancel(); r.workers.Wait() }

// Open fits connectionshttp.Options.Open. That HTTP/service boundary already
// enforced current owner/role/resource restrictions and fetched the credential.
// It passes materialized credentials only into the source CLI builder, never
// into session metadata or diagnostic logging.
func (r *Runtime) Open(caller context.Context, a auth.Context, conn connectionsrepo.Connection, workspaceID string, title, secret *string) (json.RawMessage, error) {
	ctx, done, e := r.admit(caller)
	if e != nil {
		return nil, e
	}
	defer done()
	spec, _, e := connectioncmd.BuildCommand(conn, secret, r.options.Terminal())
	if e != nil {
		return nil, e
	}
	session, e := r.spawnConnection(ctx, workspaceID, a.EffectiveUser.ID, conn, spec, conn.FirstCommand, title)
	if e != nil {
		return nil, e
	}
	raw, e := json.Marshal(session)
	if e != nil {
		return nil, core.Error{Kind: core.Internal, Detail: "encode connection session: " + e.Error()}
	}
	return raw, nil
}

// SpawnConnection is the source PtySpawner host seam, not an authorization
// endpoint. Trusted callers supply a command authorized for this saved profile.
func (r *Runtime) SpawnConnection(caller context.Context, workspaceID, userID string, conn connectionsrepo.Connection, spec sshplan.CommandSpec, firstCommand, title *string) (sessionmodel.Session, error) {
	ctx, done, e := r.admit(caller)
	if e != nil {
		return sessionmodel.Session{}, e
	}
	defer done()
	return r.spawnConnection(ctx, workspaceID, userID, conn, spec, firstCommand, title)
}
func (r *Runtime) spawnConnection(ctx context.Context, workspaceID, userID string, conn connectionsrepo.Connection, spec sshplan.CommandSpec, firstCommand, title *string) (sessionmodel.Session, error) {
	if title == nil {
		name := conn.Name
		title = &name
	}
	id := conn.ID
	session, e := r.spawn(ctx, workspaceID, userID, conn.Kind.String(), spec, title, &id, nil)
	if e != nil {
		return sessionmodel.Session{}, e
	}
	if firstCommand != nil {
		r.firstCommand(session.ID, userID, *firstCommand)
	}
	return session, nil
}

// SpawnCommand mirrors the source ad-hoc AWS/Kubernetes spawner: no saved
// ConnectionID, preserving provider/title/metadata and the caller's real spec.
// Each provider must authorize its operation before invoking this trusted seam.
func (r *Runtime) SpawnCommand(caller context.Context, workspaceID, userID, provider string, spec sshplan.CommandSpec, title string, meta json.RawMessage) (sessionmodel.Session, error) {
	ctx, done, e := r.admit(caller)
	if e != nil {
		return sessionmodel.Session{}, e
	}
	defer done()
	return r.spawn(ctx, workspaceID, userID, provider, spec, &title, nil, meta)
}
func (r *Runtime) spawn(ctx context.Context, workspaceID, userID, provider string, spec sshplan.CommandSpec, title, connectionID *string, meta json.RawMessage) (sessionmodel.Session, error) {
	ws, e := r.workspaces.Get(ctx, workspaceID)
	if e != nil {
		return sessionmodel.Session{}, e
	}
	// Original Cwd/Env/argument ordering survives the adapter. Session-row CWD
	// uses the workspace root; a nil command Cwd remains nil (process inherits
	// the daemon working directory), exactly as the source override path.
	command := pty.CommandSpec{Program: spec.Program, Args: append([]string(nil), spec.Args...), CWD: copyPointer(spec.Cwd), Env: append([][2]string(nil), spec.Env...)}
	return r.manager.Create(ctx, ws, userID, sessionmanager.CreateRequest{Kind: sessionmodel.Connection, Provider: &provider, Title: copyPointer(title), ConnectionID: copyPointer(connectionID), Meta: append(json.RawMessage(nil), meta...)}, &command)
}
func copyPointer(v *string) *string {
	if v == nil {
		return nil
	}
	s := *v
	return &s
}
func (r *Runtime) firstCommand(sessionID, userID, command string) {
	r.mu.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.mu.Unlock()
		return
	}
	r.workers.Add(1)
	r.mu.Unlock()
	go func() {
		defer r.workers.Done()
		timer := time.NewTimer(FirstCommandDelay)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-r.ctx.Done():
			return
		}
		session, e := r.manager.Get(r.ctx, sessionID)
		if e == nil {
			e = r.inputUser(r.ctx, userID, session)
		}
		if e == nil {
			e = r.manager.HumanInput(r.ctx, sessionID, userID, false, true, []byte(command+"\n"))
		}
		if e != nil && r.ctx.Err() == nil {
			r.options.Logger.Warn("first_command denied or failed", "session", sessionID, "error", e)
		}
	}()
}

// inputUser ports modules/session_input::input_user at the actual delayed write
// boundary. It intentionally uses current identity/membership/resource policy,
// independent of the original HTTP credential's cache or request lifetime.
func (r *Runtime) inputUser(ctx context.Context, userID string, session sessionmodel.Session) error {
	user, e := r.users.Get(ctx, userID)
	if e != nil {
		return e
	}
	if user.Disabled {
		return core.Error{Kind: core.Forbidden, Detail: "account disabled"}
	}
	role, e := r.roles.RoleOf(ctx, user, session.WorkspaceID)
	if e != nil {
		return e
	}
	if role == nil || (*role != auth.Editor && *role != auth.Admin) {
		return core.Error{Kind: core.Forbidden, Detail: "workspace Editor access is required for session input"}
	}
	if !user.IsRoot && user.ID != session.CreatedBy && *role != auth.Admin {
		return core.Error{Kind: core.Forbidden, Detail: "not the session owner or a workspace admin"}
	}
	return r.resources.Check(ctx, user, session)
}
