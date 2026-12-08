package dbviewer

import (
	"context"
	"reflect"
	"strings"
	"sync"
	"time"

	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/dbdrivers/completion"
	"otto/internal/dbdrivers/model"
	"otto/internal/secrets"
	"otto/internal/sqlast"
	"otto/internal/sshruntime"
	"otto/internal/state"
)

type Options struct {
	Registry          *Registry
	Secrets           secrets.SecretStore
	Parser            sqlast.Parser
	SSH               sshruntime.Options
	ClosePhaseTimeout time.Duration
}
type activeDriver struct {
	engine model.Engine
	key    string
	driver model.Driver
}
type Service struct {
	pool        *state.Store
	connections *connectionsrepo.ConnectionsRepo
	repository  *Repository
	registry    *Registry
	parser      sqlast.Parser
	access      *dbAccess
	secrets     *secretReader
	tunnels     *tunnelCache
	lifecycles  *connectionLifecycles
	// Protected by lifecycles.mu: admission, owner replacement and close capture
	// form one synchronous transition, independent of caller cancellation.
	active          map[string]activeDriver
	queryMu         sync.Mutex
	inFlight        map[string]*inFlightQuery
	finished        *finishedStore
	eligibilityTick time.Duration
	graphs          *graphCache
	completions     *completion.Cache
	multiRuns       *multiRunStore
	operations      *operationOwner
	shutdownOnce    sync.Once
	shutdownDone    chan struct{}
}

func nilInterface(v any) bool {
	return v == nil || reflect.ValueOf(v).Kind() == reflect.Pointer && reflect.ValueOf(v).IsNil()
}
func New(pool *state.Store, o Options) (*Service, error) {
	if pool == nil || pool.Reader == nil || pool.Writer == nil {
		return nil, core.Error{Kind: core.Invalid, Detail: "database viewer state store is required"}
	}
	if o.Registry == nil || len(o.Registry.drivers) == 0 || (!o.Registry.reducedEdition && len(o.Registry.drivers) != 5) {
		return nil, core.Error{Kind: core.Invalid, Detail: "database viewer requires all five native database drivers"}
	}
	if nilInterface(o.Secrets) {
		return nil, core.Error{Kind: core.Invalid, Detail: "database viewer secret store is required"}
	}
	if nilInterface(o.Parser) {
		return nil, core.Error{Kind: core.Invalid, Detail: "database viewer syntax parser is required"}
	}
	timeout := o.ClosePhaseTimeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	return &Service{pool: pool, connections: connectionsrepo.New(pool), repository: NewRepository(pool), registry: o.Registry, parser: o.Parser, access: newDBAccess(pool), secrets: newSecretReader(o.Secrets, time.Now), tunnels: newTunnelCache(nativeTunnelOpener(o.SSH), time.Now), lifecycles: newConnectionLifecycles(timeout), active: map[string]activeDriver{}, inFlight: map[string]*inFlightQuery{}, finished: newFinishedStore(), eligibilityTick: 2 * time.Second, graphs: newGraphCache(), completions: completion.NewCacheWithTTL(60*time.Second, 128), multiRuns: newMultiRunStore(), operations: newOperationOwner(), shutdownDone: make(chan struct{})}, nil
}
func (s *Service) ForgetSecret(reference string) { s.secrets.forget(reference) }

// CloseConnection snapshots in-flight handles before retirement, then captures
// only detached old driver/tunnel ownership while admission remains locked.
func (s *Service) CloseConnection(ctx context.Context, id string) error {
	return s.lifecycles.closePrepared(ctx, id, func() func() closeBundle {
		s.queryMu.Lock()
		queries := []struct {
			resolved *resolved
			token    *model.CancelToken
		}{}
		for _, q := range s.inFlight {
			if q.connection == id {
				queries = append(queries, struct {
					resolved *resolved
					token    *model.CancelToken
				}{q.resolved.clone(), q.token})
			}
		}
		s.queryMu.Unlock()
		return func() closeBundle {
			bundle := closeBundle{}
			for _, query := range queries {
				bundle.release = append(bundle.release, query.resolved.release)
			}
			prefix := id + "\x00"
			captured := []activeDriver{}
			for owner, active := range s.active {
				if owner != id && !strings.HasPrefix(owner, prefix) {
					continue
				}
				delete(s.active, owner)
				detached := active.driver.Detach(active.key)
				if detached != nil {
					captured = append(captured, activeDriver{engine: active.engine, key: active.key, driver: detached})
				}
			}
			for _, query := range queries {
				for _, old := range captured {
					if old.engine == query.resolved.config.Engine && old.key == query.resolved.config.CacheKey() {
						bundle.cancel = append(bundle.cancel, captureNativeCancel(old.driver, query.resolved.config, query.token))
						break
					}
				}
			}
			for _, old := range captured {
				driver, key := old.driver, old.key
				bundle.close = append(bundle.close, func(run context.Context) { driver.Close(run, key) })
			}
			for _, tunnel := range s.tunnels.detachConnection(id) {
				bundle.release = append(bundle.release, tunnel.retire)
			}
			return bundle
		}
	})
}

func captureNativeCancel(driver model.Driver, cfg model.Config, token *model.CancelToken) func(context.Context) {
	return func(ctx context.Context) {
		if handle := token.Handle(); handle != nil {
			_ = driver.Cancel(ctx, cfg, *handle)
		}
	}
}
