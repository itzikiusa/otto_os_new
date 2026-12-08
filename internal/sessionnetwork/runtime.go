package sessionnetwork

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"time"

	"otto/internal/access"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/sessionmodel"
	"otto/internal/sshplan"
	"otto/internal/sshruntime"
	"otto/internal/state"
	"otto/internal/workspaces"
)

type Tunnel interface {
	LocalPort() uint16
	IsAlive() bool
	LastStderr() *string
	Close() error
}
type Opener interface {
	Open(context.Context, sshplan.TunnelConfig, Endpoint) (Tunnel, error)
}
type SSHOpener struct{ Options sshruntime.Options }

func (o SSHOpener) Open(ctx context.Context, c sshplan.TunnelConfig, e Endpoint) (Tunnel, error) {
	return sshruntime.Open(ctx, c, e.RemoteHost, e.RemotePort, o.Options)
}

type Options struct {
	Opener       Opener
	PollInterval time.Duration
}
type Prepared struct {
	Env     [][2]string
	mu      sync.Mutex
	status  Status
	tunnels []Tunnel
}

func (p *Prepared) Close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, t := range p.tunnels {
		_ = t.Close()
	}
	p.tunnels = nil
}
func PrepareProfile(ctx context.Context, profile Profile, config sshplan.TunnelConfig, opener Opener) (prepared *Prepared, err error) {
	if e := profile.Validate(); e != nil {
		return nil, e
	}
	if opener == nil {
		return nil, core.Error{Kind: core.Upstream, Detail: "SSH tunnel opener is not configured"}
	}
	p := &Prepared{status: Status{ProfileID: &profile.ID, ProfileName: &profile.Name, ProfileVersion: &profile.Version, Status: "connected", Endpoints: []LocalEndpoint{}}}
	defer func() {
		if err != nil {
			p.Close()
		}
	}()
	for _, e := range profile.Endpoints {
		tunnel, eOpen := opener.Open(ctx, config, e)
		if eOpen != nil {
			return nil, eOpen
		}
		p.tunnels = append(p.tunnels, tunnel)
		port := tunnel.LocalPort()
		name := strings.ToUpper(e.Name)
		p.Env = append(p.Env, [2]string{"OTTO_TUNNEL_" + name + "_HOST", "127.0.0.1"}, [2]string{"OTTO_TUNNEL_" + name + "_PORT", strconv.Itoa(int(port))})
		if e.HostEnv != nil {
			p.Env = append(p.Env, [2]string{*e.HostEnv, "127.0.0.1"})
		}
		if e.PortEnv != nil {
			p.Env = append(p.Env, [2]string{*e.PortEnv, strconv.Itoa(int(port))})
		}
		p.status.Endpoints = append(p.status.Endpoints, LocalEndpoint{e.Name, "127.0.0.1", port, e.RemoteHost, e.RemotePort, e.HostEnv, e.PortEnv})
	}
	raw, e := json.Marshal(p.status.Endpoints)
	if e != nil {
		return nil, core.Error{Kind: core.Internal, Detail: e.Error()}
	}
	p.Env = append(p.Env, [2]string{"OTTO_NETWORK_ENDPOINTS", string(raw)})
	return p, nil
}
func Authorize(ctx context.Context, store *state.Store, user identity.User, profile Profile) (connectionsrepo.Connection, error) {
	if user.Disabled {
		return connectionsrepo.Connection{}, core.Error{Kind: core.Forbidden, Detail: "account disabled"}
	}
	role, e := workspaces.New(store).RoleOf(ctx, user, profile.WorkspaceID)
	if e != nil {
		return connectionsrepo.Connection{}, e
	}
	if role == nil {
		return connectionsrepo.Connection{}, core.Error{Kind: core.NotFound, Detail: "network profile"}
	}
	c, e := connectionsrepo.New(store).Get(ctx, profile.SSHConnectionID)
	if e != nil {
		return c, e
	}
	if c.Kind != connectionsrepo.SSH || c.WorkspaceID != nil && *c.WorkspaceID != profile.WorkspaceID {
		return c, invalid("network profile requires an SSH connection visible to its workspace")
	}
	policy, e := access.NewResourceAccessRepo(store).GetLivePolicy(ctx, access.Connection, c.ID)
	if e != nil {
		return c, e
	}
	capability := access.View
	if policy.Mode == access.Legacy {
		capability = access.Edit
	}
	if e = access.NewGrantsRepo(store).CheckGlobal(ctx, user, access.Connections, capability, "Connections execution access is required for session network profiles"); e != nil {
		return c, e
	}
	if e = access.NewResourceAccess(store).Check(ctx, user, access.ResourceRef{Kind: access.Connection, ID: c.ID}, "shell"); e != nil {
		return c, e
	}
	return c, nil
}
func SSHConfig(c connectionsrepo.Connection) (sshplan.TunnelConfig, error) {
	m, e := valueObject(c.Params)
	if e != nil {
		return sshplan.TunnelConfig{}, invalid(e.Error())
	}
	host, user := stringValue(m["host"]), stringValue(m["user"])
	validUser := !strings.HasPrefix(user, "-")
	for i := 0; i < len(user); i++ {
		b := user[i]
		if !(asciiAlpha(b) || asciiDigit(b) || b == '_' || b == '-' || b == '.') {
			validUser = false
		}
	}
	if !ValidHost(host) || !validUser {
		return sshplan.TunnelConfig{}, invalid("SSH connection needs a valid host and username")
	}
	portNumber := uint64(22)
	raw := m["port"]
	if !rawNull(raw) {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			if s != "" {
				if strings.HasPrefix(s, "+") {
					s = s[1:]
				}
				portNumber, e = strconv.ParseUint(s, 10, 16)
			}
		} else {
			portNumber, e = strconv.ParseUint(string(raw), 10, 16)
		}
		if e != nil {
			return sshplan.TunnelConfig{}, invalid("invalid SSH port")
		}
	}
	if portNumber == 0 {
		return sshplan.TunnelConfig{}, invalid("SSH port must be nonzero")
	}
	if stringValue(m["jump"]) != "" {
		return sshplan.TunnelConfig{}, invalid("network forwarding uses ProxyJump from ~/.ssh/config; move this connection's jump setting there")
	}
	config := sshplan.TunnelConfig{Host: host, User: user, Port: uint16(portNumber)}
	if path := stringValue(m["identity_file"]); path != "" {
		config.IdentityFile = &path
	}
	return config, nil
}

type active struct {
	mu      sync.Mutex
	status  Status
	tunnels []Tunnel
	cancel  chan struct{}
	once    sync.Once
}

func (a *active) stop() {
	a.once.Do(func() { close(a.cancel) })
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, t := range a.tunnels {
		_ = t.Close()
	}
	a.tunnels = nil
	if a.status.Status != "error" {
		a.status.Status = "stopped"
	}
}
func (a *active) inspect() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.tunnels) == 0 {
		return false
	}
	for _, t := range a.tunnels {
		if !t.IsAlive() {
			diagnostic := t.LastStderr()
			if diagnostic == nil {
				message := "SSH tunnel exited; restart the session to reconnect"
				diagnostic = &message
			}
			a.status.Status = "error"
			message := *diagnostic
			a.status.Error = &message
			for _, t := range a.tunnels {
				_ = t.Close()
			}
			a.tunnels = nil
			return false
		}
	}
	return true
}

type Networks struct {
	store    *state.Store
	options  Options
	mu       sync.Mutex
	live     map[string]*active
	closed   bool
	monitors sync.WaitGroup
}

func New(store *state.Store, options ...Options) *Networks {
	o := Options{}
	if len(options) > 0 {
		o = options[0]
	}
	if o.Opener == nil {
		o.Opener = SSHOpener{}
	}
	if o.PollInterval <= 0 {
		o.PollInterval = time.Second
	}
	return &Networks{store: store, options: o, live: map[string]*active{}}
}
func (n *Networks) Prepare(ctx context.Context, session sessionmodel.Session) (*Prepared, error) {
	profile, e := NewRepo(n.store).Selected(ctx, session.WorkspaceID, session.Meta)
	if e != nil || profile == nil {
		return nil, e
	}
	user, e := identity.New(n.store).Get(ctx, session.CreatedBy)
	if e != nil {
		return nil, e
	}
	connection, e := Authorize(ctx, n.store, user, *profile)
	if e != nil {
		return nil, e
	}
	config, e := SSHConfig(connection)
	if e != nil {
		return nil, e
	}
	return PrepareProfile(ctx, *profile, config, n.options.Opener)
}
func (n *Networks) Status(id string) Status {
	n.mu.Lock()
	entry := n.live[id]
	n.mu.Unlock()
	if entry == nil {
		return DefaultStatus()
	}
	entry.mu.Lock()
	defer entry.mu.Unlock()
	return cloneStatus(entry.status)
}
func cloneStatus(s Status) Status {
	raw, _ := json.Marshal(s)
	var clone Status
	_ = json.Unmarshal(raw, &clone)
	return clone
}
func (n *Networks) Clear(id string) {
	n.mu.Lock()
	old := n.live[id]
	delete(n.live, id)
	n.mu.Unlock()
	if old != nil {
		old.stop()
	}
}

// Activate consumes Prepared's tunnel ownership. A closed exit channel means
// the PTY child exited, independently of when its output is fully drained.
func (n *Networks) Activate(id string, prepared *Prepared, exited <-chan struct{}) {
	n.mu.Lock()
	old := n.live[id]
	delete(n.live, id)
	if prepared == nil {
		n.mu.Unlock()
		if old != nil {
			old.stop()
		}
		return
	}
	if n.closed {
		n.mu.Unlock()
		prepared.Close()
		if old != nil {
			old.stop()
		}
		return
	}
	prepared.mu.Lock()
	entry := &active{status: prepared.status, tunnels: prepared.tunnels, cancel: make(chan struct{})}
	prepared.tunnels = nil
	prepared.mu.Unlock()
	n.live[id] = entry
	n.monitors.Add(1)
	n.mu.Unlock()
	if old != nil {
		old.stop()
	}
	go func() {
		defer n.monitors.Done()
		ticker := time.NewTicker(n.options.PollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-exited:
				entry.stop()
				return
			case <-entry.cancel:
				return
			default:
			}
			n.mu.Lock()
			current := n.live[id] == entry && !n.closed
			n.mu.Unlock()
			if !current {
				entry.stop()
				return
			}
			if !entry.inspect() {
				return
			}
			select {
			case <-ticker.C:
			case <-exited:
				entry.stop()
				return
			case <-entry.cancel:
				return
			}
		}
	}()
}
func (n *Networks) Close() {
	n.mu.Lock()
	n.closed = true
	entries := make([]*active, 0, len(n.live))
	for _, entry := range n.live {
		entries = append(entries, entry)
	}
	clear(n.live)
	n.mu.Unlock()
	for _, entry := range entries {
		entry.stop()
	}
	n.monitors.Wait()
}
