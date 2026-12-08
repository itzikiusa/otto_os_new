package brokers

import (
	"context"
	"encoding/json"
	"net"
	"reflect"
	"strings"
	"sync"
	"time"

	"otto/internal/brokers/proxy"
	"otto/internal/brokersrepo"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/secrets"
	"otto/internal/sshplan"
)

type ServiceOptions struct {
	Lifecycle context.Context
	Kafka     KafkaClientOptions
	Proxy     proxy.Options
	Audit     *brokersrepo.AuditRepo
	Ops       *brokersrepo.OpsRepo
}
type clusterOpenGate struct{ token chan struct{} }

func newClusterOpenGate() *clusterOpenGate {
	g := &clusterOpenGate{token: make(chan struct{}, 1)}
	g.token <- struct{}{}
	return g
}
func (g *clusterOpenGate) lock(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-g.token:
		return nil
	}
}
func (g *clusterOpenGate) tryLock() bool {
	select {
	case <-g.token:
		return true
	default:
		return false
	}
}
func (g *clusterOpenGate) unlock() { g.token <- struct{}{} }

type pooledGeneration struct {
	generation        *connectionGeneration
	created, lastUsed time.Time
}
type cleanupPolicyKey struct{ cluster, topic string }
type cleanupPolicyEntry struct {
	at     time.Time
	policy *string
}
type generationMetrics struct {
	url        string
	skipVerify bool
}

// Service retains actual profile repositories, secrets, clients and transport
// generations. Policy decisions remain in the HTTP host; this is no mock backend.
type Service struct {
	repo                     *brokersrepo.ClustersRepo
	secrets                  secrets.SecretStore
	options                  ServiceOptions
	ctx                      context.Context
	cancel                   context.CancelFunc
	mu                       sync.Mutex
	closed                   bool
	done                     chan struct{}
	operations               sync.WaitGroup
	background               sync.WaitGroup
	metricsHTTP              *MetricsClients
	pool                     map[string]pooledGeneration
	tunnels                  map[string]*sharedBrokerTunnel
	clientLocks, tunnelLocks map[string]*clusterOpenGate
	sweepLocks               map[string]*clusterOpenGate
	generations              map[*connectionGeneration]struct{}
	ownedTunnels             map[*sharedBrokerTunnel]struct{}
	policyCache              map[cleanupPolicyKey]cleanupPolicyEntry
	groupDenied              map[string]bool
	groupCatalogs            map[string]*clusterGroupCatalog
	groupLagSeq              uint64
	nextCatalogGen           uint64
	groupLagWaitTime         time.Duration
	groupLagTTLTime          time.Duration
	groupCatalogTime         time.Duration
	samplers                 map[string]*serviceSampler
}

// A non-nil interface can still contain an absent borrowed store. Reject it
// before starting recovery or retaining a credential dependency.
func nilSecretStore(store secrets.SecretStore) bool {
	if store == nil {
		return true
	}
	value := reflect.ValueOf(store)
	switch value.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return value.IsNil()
	}
	return false
}

func NewService(repo *brokersrepo.ClustersRepo, store secrets.SecretStore, options ServiceOptions) (*Service, error) {
	if repo == nil || nilSecretStore(store) {
		return nil, core.Error{Kind: core.Internal, Detail: "broker repository and secrets are required"}
	}
	parent := options.Lifecycle
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	service := &Service{repo: repo, secrets: store, options: options, ctx: ctx, cancel: cancel, done: make(chan struct{}),
		pool: make(map[string]pooledGeneration), tunnels: make(map[string]*sharedBrokerTunnel), clientLocks: make(map[string]*clusterOpenGate), tunnelLocks: make(map[string]*clusterOpenGate),
		generations: make(map[*connectionGeneration]struct{}), ownedTunnels: make(map[*sharedBrokerTunnel]struct{}), policyCache: make(map[cleanupPolicyKey]cleanupPolicyEntry),
		groupDenied: make(map[string]bool), groupCatalogs: make(map[string]*clusterGroupCatalog), groupLagWaitTime: groupLagWait, groupLagTTLTime: groupLagTTL, groupCatalogTime: groupCatalogTTL, samplers: make(map[string]*serviceSampler), sweepLocks: make(map[string]*clusterOpenGate)}
	service.metricsHTTP = NewMetricsClients(ctx)
	service.startReplayRecovery()
	return service, nil
}
func (s *Service) operation(parent context.Context) (context.Context, func(), error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, nil, net.ErrClosed
	}
	s.operations.Add(1)
	s.mu.Unlock()
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(s.ctx, cancel)
	return ctx, func() { stop(); cancel(); s.operations.Done() }, nil
}
func (s *Service) openLock(id string) *clusterOpenGate {
	s.mu.Lock()
	defer s.mu.Unlock()
	gate := s.clientLocks[id]
	if gate == nil {
		gate = newClusterOpenGate()
		s.clientLocks[id] = gate
	}
	return gate
}
func (s *Service) tunnelLock(id string) *clusterOpenGate {
	s.mu.Lock()
	defer s.mu.Unlock()
	gate := s.tunnelLocks[id]
	if gate == nil {
		gate = newClusterOpenGate()
		s.tunnelLocks[id] = gate
	}
	return gate
}

// A cached generation has one pool reference plus one reference per operation.
// Eviction drops only the pool reference, mirroring the source Arc lease.
type connectionGeneration struct {
	owner    *Service
	client   *KafkaClient
	registry *SchemaRegistry
	tunnel   *sharedBrokerTunnel
	metrics  *generationMetrics
	mu       sync.Mutex
	refs     int
	once     sync.Once
	done     chan struct{}
}
type ConnectionLease struct {
	generation *connectionGeneration
	once       sync.Once
}

func (l *ConnectionLease) Client() *KafkaClient      { return l.generation.client }
func (l *ConnectionLease) Registry() *SchemaRegistry { return l.generation.registry }
func (l *ConnectionLease) Release()                  { l.once.Do(l.generation.release) }
func (g *connectionGeneration) lease() *ConnectionLease {
	g.mu.Lock()
	g.refs++
	g.mu.Unlock()
	return &ConnectionLease{generation: g}
}
func (g *connectionGeneration) release() {
	g.mu.Lock()
	g.refs--
	last := g.refs == 0
	g.mu.Unlock()
	if last {
		g.startClose()
	}
}
func (g *connectionGeneration) startClose() {
	g.once.Do(func() {
		go func() {
			g.client.Close()
			if g.registry != nil {
				g.registry.Close()
			}
			if g.tunnel != nil {
				g.tunnel.release()
			}
			g.owner.mu.Lock()
			delete(g.owner.generations, g)
			g.owner.mu.Unlock()
			close(g.done)
		}()
	})
}

type sharedBrokerTunnel struct {
	owner  *Service
	tunnel *proxy.BrokerTunnel
	cancel context.CancelFunc
	mu     sync.Mutex
	refs   int
	once   sync.Once
	done   chan struct{}
}

func (t *sharedBrokerTunnel) retain() { t.mu.Lock(); t.refs++; t.mu.Unlock() }
func (t *sharedBrokerTunnel) release() {
	t.mu.Lock()
	t.refs--
	last := t.refs == 0
	t.mu.Unlock()
	if last {
		t.startClose()
	}
}
func (t *sharedBrokerTunnel) startClose() {
	t.once.Do(func() {
		go func() {
			t.tunnel.Close()
			if t.cancel != nil {
				t.cancel()
			}
			t.owner.mu.Lock()
			delete(t.owner.ownedTunnels, t)
			t.owner.mu.Unlock()
			close(t.done)
		}()
	})
}

func (s *Service) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		<-s.done
		return
	}
	s.closed = true
	cancelSweeps := s.detachAllGroupCatalogsLocked()
	s.cancel()
	s.mu.Unlock()
	for _, cancelSweep := range cancelSweeps {
		cancelSweep()
	}
	s.operations.Wait()
	s.background.Wait()
	s.metricsHTTP.Close()
	s.mu.Lock()
	owned := make([]*connectionGeneration, 0, len(s.generations))
	for generation := range s.generations {
		owned = append(owned, generation)
	}
	transports := make([]*sharedBrokerTunnel, 0, len(s.ownedTunnels))
	for tunnel := range s.ownedTunnels {
		transports = append(transports, tunnel)
	}
	pooled := s.pool
	s.pool = make(map[string]pooledGeneration)
	tunnels := s.tunnels
	s.tunnels = make(map[string]*sharedBrokerTunnel)
	s.mu.Unlock()
	for _, entry := range pooled {
		entry.generation.release()
	}
	for _, tunnel := range tunnels {
		tunnel.release()
	}
	// Shutdown interrupts all outstanding references after closing admission.
	// Normal edit/TTL/idle eviction never takes this force-close path.
	for _, generation := range owned {
		generation.startClose()
	}
	for _, generation := range owned {
		<-generation.done
	}
	for _, tunnel := range transports {
		tunnel.startClose()
	}
	for _, tunnel := range transports {
		<-tunnel.done
	}
	close(s.done)
}

func (s *Service) pooledClient(id string) *ConnectionLease {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, exists := s.pool[id]
	if !exists || time.Since(entry.created) >= 30*time.Minute {
		return nil
	}
	if entry.generation.tunnel != nil && !entry.generation.tunnel.tunnel.IsAlive() {
		return nil
	}
	entry.lastUsed = time.Now()
	s.pool[id] = entry
	return entry.generation.lease()
}
func (s *Service) clientFor(parent context.Context, id string) (*ConnectionLease, error) {
	ctx, done, err := s.operation(parent)
	if err != nil {
		return nil, err
	}
	defer done()
	if hit := s.pooledClient(id); hit != nil {
		return hit, nil
	}
	gate := s.openLock(id)
	if err = gate.lock(ctx); err != nil {
		return nil, err
	}
	defer gate.unlock()
	if hit := s.pooledClient(id); hit != nil {
		return hit, nil
	}
	row, err := s.repo.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	spec, registry, tunnel, err := s.prepare(ctx, row)
	if err != nil {
		return nil, err
	}
	options := s.options.Kafka
	options.Lifecycle = s.ctx
	client, err := ConnectKafka(spec, options)
	if err != nil {
		if registry != nil {
			registry.Close()
		}
		if tunnel != nil {
			tunnel.release()
		}
		return nil, err
	}
	generation := &connectionGeneration{owner: s, client: client, registry: registry, tunnel: tunnel, refs: 1, done: make(chan struct{})}
	if row.MetricsURL != nil {
		generation.metrics = &generationMetrics{url: *row.MetricsURL, skipVerify: row.TLSSkipVerify}
	}
	now := time.Now()
	s.mu.Lock()
	old, exists := s.pool[id]
	s.pool[id] = pooledGeneration{generation: generation, created: now, lastUsed: now}
	s.generations[generation] = struct{}{}
	var cancelSweep context.CancelFunc
	if exists && old.generation != generation {
		cancelSweep = s.detachGroupCatalogLocked(id)
	}
	s.mu.Unlock()
	if cancelSweep != nil {
		cancelSweep()
	}
	if exists {
		old.generation.release()
	}
	return generation.lease(), nil
}
func (s *Service) tunnelFor(ctx context.Context, row brokersrepo.BrokerClusterRow, config TunnelConfig, security SecurityProtocol) (*sharedBrokerTunnel, error) {
	live := func() *sharedBrokerTunnel {
		s.mu.Lock()
		defer s.mu.Unlock()
		tunnel := s.tunnels[row.ID]
		if tunnel != nil && tunnel.tunnel.IsAlive() {
			tunnel.retain()
			return tunnel
		}
		return nil
	}
	if tunnel := live(); tunnel != nil {
		return tunnel, nil
	}
	gate := s.tunnelLock(row.ID)
	if err := gate.lock(ctx); err != nil {
		return nil, err
	}
	defer gate.unlock()
	if tunnel := live(); tunnel != nil {
		return tunnel, nil
	}
	// Opening can be cancelled before readiness, but a published tunnel belongs
	// to the service lifetime rather than this particular lookup request.
	openCtx, cancel := context.WithCancel(s.ctx)
	stop := context.AfterFunc(ctx, cancel)
	tunnel, err := proxy.OpenBrokerTunnel(openCtx, sshplan.TunnelConfig(config), row.BootstrapServers, security.UsesTLS(), row.TLSSkipVerify, s.options.Proxy)
	if err != nil {
		stop()
		cancel()
		return nil, err
	}
	if !stop() && ctx.Err() != nil {
		tunnel.Close()
		cancel()
		return nil, ctx.Err()
	}
	// The context remains owned until the tunnel closes. Its parent cancels at
	// shutdown; this cancellation closure is retained in the close owner below.
	owned := &sharedBrokerTunnel{owner: s, tunnel: tunnel, cancel: cancel, refs: 1, done: make(chan struct{})}
	s.mu.Lock()
	old := s.tunnels[row.ID]
	s.tunnels[row.ID] = owned
	s.ownedTunnels[owned] = struct{}{}
	s.mu.Unlock()
	if old != nil {
		old.release()
	}
	owned.retain()
	return owned, nil
}
func (s *Service) readSecret(ref *string) (*string, error) {
	if ref == nil {
		return nil, nil
	}
	value, ok, err := s.secrets.Get(*ref)
	if err != nil || !ok {
		return nil, err
	}
	return &value, nil
}
func (s *Service) prepare(ctx context.Context, row brokersrepo.BrokerClusterRow) (KafkaConnSpec, *SchemaRegistry, *sharedBrokerTunnel, error) {
	password, err := s.readSecret(row.SecretRef)
	if err != nil {
		return KafkaConnSpec{}, nil, nil, err
	}
	security, ok := ParseSecurityProtocol(row.SecurityProtocol)
	if !ok {
		security = Plaintext
	}
	var mechanism *SASLMechanism
	if row.SASLMechanism != nil {
		if parsed, ok := ParseSASLMechanism(*row.SASLMechanism); ok {
			mechanism = &parsed
		}
	}
	spec := KafkaConnSpec{BootstrapServers: row.BootstrapServers, SecurityProtocol: security, SASLMechanism: mechanism, SASLUsername: row.SASLUsername, SASLPassword: password, TLSSkipVerify: row.TLSSkipVerify}
	var config *TunnelConfig
	if row.SSHConfig != nil {
		var parsed TunnelConfig
		if json.Unmarshal([]byte(*row.SSHConfig), &parsed) == nil {
			config = &parsed
		}
	}
	var tunnel *sharedBrokerTunnel
	var socksURL *string
	if config != nil {
		tunnel, err = s.tunnelFor(ctx, row, *config, security)
		if err != nil {
			return KafkaConnSpec{}, nil, nil, err
		}
		spec.BootstrapServers = tunnel.tunnel.LocalBootstrap()
		spec.SecurityProtocol = localKafkaSecurity(security)
		spec.TLSSkipVerify = false
		url := tunnel.tunnel.SOCKSURL()
		socksURL = &url
	}
	var registry *SchemaRegistry
	if row.SchemaRegistryURL != nil && *row.SchemaRegistryURL != "" {
		password, err = s.readSecret(row.SRSecretRef)
		if err == nil {
			registry, err = NewSchemaRegistry(*row.SchemaRegistryURL, row.SchemaRegistryUsername, password, row.TLSSkipVerify, socksURL, RegistryOptions{Lifecycle: s.ctx})
		}
		if err != nil {
			if tunnel != nil {
				tunnel.release()
			}
			return KafkaConnSpec{}, nil, nil, err
		}
	}
	return spec, registry, tunnel, nil
}
func localKafkaSecurity(protocol SecurityProtocol) SecurityProtocol {
	switch protocol {
	case SSL:
		return Plaintext
	case SASLSSL:
		return SASLPlaintext
	default:
		return protocol
	}
}

func (s *Service) evict(id string) {
	s.mu.Lock()
	entry, exists := s.pool[id]
	delete(s.pool, id)
	tunnel := s.tunnels[id]
	delete(s.tunnels, id)
	for key := range s.policyCache {
		if key.cluster == id {
			delete(s.policyCache, key)
		}
	}
	delete(s.samplers, id)
	delete(s.groupDenied, id)
	cancelSweep := s.detachGroupCatalogLocked(id)
	s.mu.Unlock()
	if cancelSweep != nil {
		cancelSweep()
	}
	if exists {
		entry.generation.release()
	}
	if tunnel != nil {
		tunnel.release()
	}
}
func (s *Service) ReapIdle(idle time.Duration) int {
	_, done, err := s.operation(context.Background())
	if err != nil {
		return 0
	}
	defer done()
	s.mu.Lock()
	var ids []string
	for id, entry := range s.pool {
		if time.Since(entry.lastUsed) > idle {
			ids = append(ids, id)
		}
	}
	s.mu.Unlock()
	count := 0
	for _, id := range ids {
		gate := s.openLock(id)
		if !gate.tryLock() {
			continue
		}
		s.mu.Lock()
		entry, exists := s.pool[id]
		var tunnel *sharedBrokerTunnel
		var cancelSweep context.CancelFunc
		if exists && time.Since(entry.lastUsed) > idle {
			delete(s.pool, id)
			tunnel = s.tunnels[id]
			delete(s.tunnels, id)
			cancelSweep = s.detachGroupCatalogLocked(id)
			count++
		} else {
			exists = false
		}
		s.mu.Unlock()
		gate.unlock()
		if cancelSweep != nil {
			cancelSweep()
		}
		if exists {
			entry.generation.release()
		}
		if tunnel != nil {
			tunnel.release()
		}
	}
	return count
}

func (s *Service) GetRow(ctx context.Context, id string) (brokersrepo.BrokerClusterRow, error) {
	ctx, done, err := s.operation(ctx)
	if err != nil {
		return brokersrepo.BrokerClusterRow{}, err
	}
	defer done()
	return s.repo.Get(ctx, id)
}
func (s *Service) GetCluster(ctx context.Context, id string) (BrokerCluster, error) {
	ctx, done, err := s.operation(ctx)
	if err != nil {
		return BrokerCluster{}, err
	}
	defer done()
	row, err := s.repo.Get(ctx, id)
	if err != nil {
		return BrokerCluster{}, err
	}
	return clusterFromRow(row), nil
}
func (s *Service) ListClusters(ctx context.Context, workspace string) ([]BrokerCluster, error) {
	ctx, done, err := s.operation(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	rows, err := s.repo.ListVisible(ctx, workspace)
	if err != nil {
		return nil, err
	}
	out := make([]BrokerCluster, 0, len(rows))
	for _, row := range rows {
		out = append(out, clusterFromRow(row))
	}
	return out, nil
}
func validateCluster(req UpsertClusterReq) error {
	if strings.TrimSpace(req.Name) == "" {
		return core.Error{Kind: core.Invalid, Detail: "name is required"}
	}
	if strings.TrimSpace(req.BootstrapServers) == "" {
		return core.Error{Kind: core.Invalid, Detail: "bootstrap_servers is required"}
	}
	if req.SecurityProtocol.UsesSASL() && normClusterString(req.SASLUsername) == nil {
		return core.Error{Kind: core.Invalid, Detail: "sasl_username is required for SASL security protocols"}
	}
	return nil
}
func normClusterString(value *string) *string {
	if value == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*value)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}
func clusterSSHJSON(value *TunnelConfig) *string {
	if value == nil {
		return nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	text := string(raw)
	return &text
}
func clusterFromRow(row brokersrepo.BrokerClusterRow) BrokerCluster {
	security, ok := ParseSecurityProtocol(row.SecurityProtocol)
	if !ok {
		security = Plaintext
	}
	var mechanism *SASLMechanism
	if row.SASLMechanism != nil {
		if value, ok := ParseSASLMechanism(*row.SASLMechanism); ok {
			mechanism = &value
		}
	}
	environment, ok := connectionsrepo.ParseEnvironment(row.Environment)
	if !ok {
		environment = connectionsrepo.Dev
	}
	var ssh *TunnelConfig
	if row.SSHConfig != nil {
		var value TunnelConfig
		if json.Unmarshal([]byte(*row.SSHConfig), &value) == nil {
			ssh = &value
		}
	}
	return BrokerCluster{ID: row.ID, WorkspaceID: row.WorkspaceID, Name: row.Name, BootstrapServers: row.BootstrapServers, SecurityProtocol: security, SASLMechanism: mechanism, SASLUsername: row.SASLUsername,
		HasSASLPassword: row.SecretRef != nil, TLSSkipVerify: row.TLSSkipVerify, SchemaRegistryURL: row.SchemaRegistryURL, SchemaRegistryUsername: row.SchemaRegistryUsername, HasSRPassword: row.SRSecretRef != nil,
		MetricsURL: row.MetricsURL, Color: row.Color, SSH: ssh, SectionID: row.SectionID, Environment: environment, ReadOnly: row.ReadOnly, CreatedBy: row.CreatedBy, CreatedAt: row.CreatedAt}
}
func fullClusterUpdate(row brokersrepo.BrokerClusterRow) brokersrepo.UpdateBrokerCluster {
	return brokersrepo.UpdateBrokerCluster{Name: row.Name, BootstrapServers: row.BootstrapServers, SecurityProtocol: row.SecurityProtocol, SASLMechanism: row.SASLMechanism, SASLUsername: row.SASLUsername,
		TLSSkipVerify: row.TLSSkipVerify, SchemaRegistryURL: row.SchemaRegistryURL, SchemaRegistryUsername: row.SchemaRegistryUsername, MetricsURL: row.MetricsURL, Color: row.Color}
}
func (s *Service) CreateCluster(parent context.Context, workspace *string, createdBy string, req UpsertClusterReq) (BrokerCluster, error) {
	if err := validateCluster(req); err != nil {
		return BrokerCluster{}, err
	}
	ctx, done, err := s.operation(parent)
	if err != nil {
		return BrokerCluster{}, err
	}
	defer done()
	var mechanism *string
	if req.SASLMechanism != nil {
		value := req.SASLMechanism.String()
		mechanism = &value
	}
	var ssh *string
	if req.SSH != nil {
		ssh = clusterSSHJSON(*req.SSH)
	}
	var section *string
	if req.SectionID != nil {
		section = *req.SectionID
	}
	environment := "dev"
	if req.Environment != nil {
		environment = req.Environment.String()
	}
	tlsVerify, readOnly := false, false
	if req.TLSSkipVerify != nil {
		tlsVerify = *req.TLSSkipVerify
	}
	if req.ReadOnly != nil {
		readOnly = *req.ReadOnly
	}
	row, err := s.repo.Create(ctx, brokersrepo.NewBrokerCluster{WorkspaceID: workspace, Name: req.Name, BootstrapServers: req.BootstrapServers, SecurityProtocol: req.SecurityProtocol.String(), SASLMechanism: mechanism,
		SASLUsername: normClusterString(req.SASLUsername), TLSSkipVerify: tlsVerify, SchemaRegistryURL: normClusterString(req.SchemaRegistryURL), SchemaRegistryUsername: normClusterString(req.SchemaRegistryUsername),
		MetricsURL: normClusterString(req.MetricsURL), Color: normClusterString(req.Color), SSHConfig: ssh, SectionID: section, Environment: environment, ReadOnly: readOnly, CreatedBy: createdBy})
	if err != nil {
		return BrokerCluster{}, err
	}
	update := fullClusterUpdate(row)
	if req.SASLPassword != nil && *req.SASLPassword != "" {
		ref := "broker-" + row.ID
		if err = s.secrets.Put(ref, *req.SASLPassword); err != nil {
			return BrokerCluster{}, err
		}
		value := &ref
		update.SecretRef = &value
	}
	if req.SchemaRegistryPassword != nil && *req.SchemaRegistryPassword != "" {
		ref := "broker-sr-" + row.ID
		if err = s.secrets.Put(ref, *req.SchemaRegistryPassword); err != nil {
			return BrokerCluster{}, err
		}
		value := &ref
		update.SRSecretRef = &value
	}
	if update.SecretRef != nil || update.SRSecretRef != nil {
		row, err = s.repo.Update(ctx, row.ID, update)
		if err != nil {
			return BrokerCluster{}, err
		}
	}
	return clusterFromRow(row), nil
}
func (s *Service) secretChange(key string, existing, provided *string) (**string, error) {
	if provided == nil {
		return nil, nil
	}
	var result *string
	if *provided == "" {
		if existing != nil {
			s.secrets.Delete(*existing)
		}
	} else {
		if err := s.secrets.Put(key, *provided); err != nil {
			return nil, err
		}
		result = &key
	}
	return &result, nil
}
func (s *Service) UpdateCluster(parent context.Context, id string, req UpsertClusterReq) (BrokerCluster, error) {
	if err := validateCluster(req); err != nil {
		return BrokerCluster{}, err
	}
	ctx, done, err := s.operation(parent)
	if err != nil {
		return BrokerCluster{}, err
	}
	defer done()
	gate := s.openLock(id)
	if err = gate.lock(ctx); err != nil {
		return BrokerCluster{}, err
	}
	defer gate.unlock()
	row, err := s.repo.Get(ctx, id)
	if err != nil {
		return BrokerCluster{}, err
	}
	secret, err := s.secretChange("broker-"+id, row.SecretRef, req.SASLPassword)
	if err != nil {
		return BrokerCluster{}, err
	}
	srSecret, err := s.secretChange("broker-sr-"+id, row.SRSecretRef, req.SchemaRegistryPassword)
	if err != nil {
		return BrokerCluster{}, err
	}
	var mechanism *string
	if req.SASLMechanism != nil {
		value := req.SASLMechanism.String()
		mechanism = &value
	}
	var ssh **string
	if req.SSH != nil {
		value := clusterSSHJSON(*req.SSH)
		ssh = &value
	}
	var environment *string
	if req.Environment != nil {
		value := req.Environment.String()
		environment = &value
	}
	tlsVerify := row.TLSSkipVerify
	if req.TLSSkipVerify != nil {
		tlsVerify = *req.TLSSkipVerify
	}
	row, err = s.repo.Update(ctx, id, brokersrepo.UpdateBrokerCluster{Name: req.Name, BootstrapServers: req.BootstrapServers, SecurityProtocol: req.SecurityProtocol.String(), SASLMechanism: mechanism,
		SASLUsername: normClusterString(req.SASLUsername), TLSSkipVerify: tlsVerify, SchemaRegistryURL: normClusterString(req.SchemaRegistryURL), SchemaRegistryUsername: normClusterString(req.SchemaRegistryUsername),
		MetricsURL: normClusterString(req.MetricsURL), Color: normClusterString(req.Color), SSHConfig: ssh, SectionID: req.SectionID, SecretRef: secret, SRSecretRef: srSecret, Environment: environment, ReadOnly: req.ReadOnly})
	if err != nil {
		return BrokerCluster{}, err
	}
	s.evict(id)
	return clusterFromRow(row), nil
}
func (s *Service) DeleteCluster(parent context.Context, id string) error {
	ctx, done, err := s.operation(parent)
	if err != nil {
		return err
	}
	defer done()
	gate := s.openLock(id)
	if err = gate.lock(ctx); err != nil {
		return err
	}
	defer gate.unlock()
	row, err := s.repo.Get(ctx, id)
	if err != nil {
		return err
	}
	if row.SecretRef != nil {
		s.secrets.Delete(*row.SecretRef)
	}
	if row.SRSecretRef != nil {
		s.secrets.Delete(*row.SRSecretRef)
	}
	if err = s.repo.Delete(ctx, id); err != nil {
		return err
	}
	s.evict(id)
	return nil
}
