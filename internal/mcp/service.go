package mcp

import (
	"context"
	"errors"
	"otto/internal/core"
	"otto/internal/redact"
	"otto/internal/state"
	"sync"
	"time"
)

type ServerRegistry interface {
	Get(context.Context, string) (ServerDetail, error)
	ListAllManaged(context.Context) ([]ServerDetail, error)
	SetHealth(context.Context, string, string, *int64, *string) error
	SetToolsMeta(context.Context, string, int64) error
}
type ToolRepository interface {
	ToolLister
	GetByName(context.Context, string, string) (Tool, error)
	UpsertDiscovered(context.Context, string, []DiscoveredTool) error
}
type ApprovalExpirer interface {
	ExpireStale(context.Context) (int64, error)
}
type ServiceOptions struct {
	Store                  *state.Store
	Registry               ServerRegistry
	Tools                  ToolRepository
	Approvals              ApprovalExpirer
	Secrets                SecretReader
	Policies               PolicyRepository
	Allowlist              AllowlistRepository
	CallLog                CallLogRepository
	ProjectProviderCatalog func(context.Context, []byte) ([]byte, bool)
	DisableInstalledMCP    bool
}

// Service owns its outbound clients, not the shared SQLite or secret store.
// Discovery and probes use actual reusable clients; governance is layered onto
// this same pool rather than bypassing admission with another transport.
type Service struct {
	options     ServiceOptions
	clients     providerTransport
	ctx         context.Context
	cancel      context.CancelFunc
	mu          sync.Mutex
	closed      bool
	workers     sync.WaitGroup
	secretLocks secretLockSet
}

func NewService(parent context.Context, options ServiceOptions) (*Service, error) {
	if parent == nil || options.Registry == nil || options.Tools == nil || options.Approvals == nil {
		return nil, errors.New("MCP service requires lifetime, registry, tools and approvals repositories")
	}
	ctx, cancel := context.WithCancel(parent)
	options.DisableInstalledMCP = options.DisableInstalledMCP || !ProviderTransportCompiled
	var clients providerTransport = disabledProviderTransport{}
	if options.DisableInstalledMCP {
		options.ProjectProviderCatalog = nil
	} else {
		clients = newProviderTransport(options.Secrets)
	}
	return &Service{options: options, clients: clients, ctx: ctx, cancel: cancel}, nil
}
func (s *Service) admitProvider(parent context.Context) (context.Context, func(), error) {
	if s.options.DisableInstalledMCP {
		return nil, nil, providerDisabledError()
	}
	return s.admit(parent)
}
func (s *Service) admit(parent context.Context) (context.Context, func(), error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, nil, core.Error{Kind: core.Conflict, Detail: "MCP service is closed"}
	}
	s.workers.Add(1)
	s.mu.Unlock()
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(s.ctx, cancel)
	return ctx, func() { stop(); cancel(); s.workers.Done() }, nil
}
func (s *Service) Close() {
	s.mu.Lock()
	s.closed = true
	s.cancel()
	s.mu.Unlock()
	s.workers.Wait()
	s.clients.Close()
}
func (s *Service) PooledClients() int    { return s.clients.Len() }
func (s *Service) EvictClient(id string) { s.clients.Evict(id) }
func (s *Service) ReapIdleClients()      { s.clients.ReapIdle() }

func (s *Service) Discover(parent context.Context, id string) ([]Tool, error) {
	ctx, done, err := s.admitProvider(parent)
	if err != nil {
		return nil, err
	}
	defer done()
	server, err := s.options.Registry.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	lease, err := s.clients.Checkout(server)
	if err != nil {
		return nil, err
	}
	defer lease.Release()
	raw, err := lease.Client().ListTools(ctx)
	if err != nil {
		return nil, core.Error{Kind: core.Internal, Detail: "discover: " + err.Error()}
	}
	discovered := s.projectCatalog(ctx, raw)
	if err = s.options.Tools.UpsertDiscovered(ctx, id, discovered); err != nil {
		return nil, err
	}
	if err = s.options.Registry.SetToolsMeta(ctx, id, int64(len(discovered))); err != nil {
		return nil, err
	}
	return s.options.Tools.ListForServer(ctx, id)
}
func (s *Service) HealthCheck(parent context.Context, id string) (ServerDetail, error) {
	ctx, done, err := s.admitProvider(parent)
	if err != nil {
		return ServerDetail{}, err
	}
	defer done()
	return s.healthCheck(ctx, id)
}
func (s *Service) healthCheck(ctx context.Context, id string) (ServerDetail, error) {
	server, err := s.options.Registry.Get(ctx, id)
	if err != nil {
		return ServerDetail{}, err
	}
	if !server.Enabled {
		if err = s.options.Registry.SetHealth(ctx, id, "disabled", nil, nil); err != nil {
			return ServerDetail{}, err
		}
		return s.options.Registry.Get(ctx, id)
	}
	lease, err := s.clients.Checkout(server)
	if err != nil {
		return ServerDetail{}, err
	}
	defer lease.Release()
	start := time.Now()
	result := lease.Client().Health(ctx)
	latency := time.Since(start).Milliseconds()
	if err = s.recordHealth(ctx, server, result, &latency); err != nil {
		return ServerDetail{}, err
	}
	return s.options.Registry.Get(ctx, id)
}
func (s *Service) recordHealth(ctx context.Context, server ServerDetail, result error, latency *int64) error {
	status := "healthy"
	var failure *string
	if result != nil {
		status = "unhealthy"
		value := redact.RedactText(result.Error()).Value
		failure = &value
	}
	if latency == nil && server.HealthStatus == status {
		return nil
	}
	return s.options.Registry.SetHealth(ctx, server.ID, status, latency, failure)
}
func (s *Service) HealthSweep(parent context.Context) {
	ctx, done, err := s.admit(parent)
	if err != nil {
		return
	}
	defer done()
	if s.options.DisableInstalledMCP {
		// Native Otto tools share approval expiry with saved providers.
		_, _ = s.options.Approvals.ExpireStale(ctx)
		return
	}
	s.clients.ReapIdle()
	servers, err := s.options.Registry.ListAllManaged(ctx)
	if err != nil {
		return
	}
	for _, server := range servers {
		if !server.Enabled {
			continue
		}
		lease := s.clients.borrowRecent(server.ID)
		live := lease != nil && lease.Client().HasLiveSession()
		action := SweepFor(live, s.clients.UsedAgo(server.ID))
		if action == SweepPingLive && lease != nil {
			start := time.Now()
			_, err := lease.Client().ListTools(ctx)
			latency := time.Since(start).Milliseconds()
			_ = s.recordHealth(ctx, server, err, &latency)
		} else if action == SweepProbe {
			_, _ = s.healthCheck(ctx, server.ID)
		}
		if lease != nil {
			lease.Release()
		}
	}
	_, _ = s.options.Approvals.ExpireStale(ctx)
}
