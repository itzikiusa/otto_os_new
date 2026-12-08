package monitor

// Source: monitor/collector.rs run_cycle_with. Dependencies are the actual
// store, host factory, usage sink, bus and profile-shared monitoring state.
import (
	"context"
	"fmt"
	"otto/internal/audit"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/k8s"
	"otto/internal/state"
	"sort"
	"strings"
	"sync"
	"time"
)

type KubectlFactory interface {
	KubectlFor(context.Context, k8s.Cluster) (*k8s.Kubectl, error)
}
type CollectorOptions struct {
	Store        *state.Store
	Factory      KubectlFactory
	Sink         k8s.MonitorSink
	Events       *events.Bus
	Cache        *DashboardCache
	Counters     *CounterState
	Latest       *LatestSnapshots
	ProxyOptions k8s.ProxyOptions
	Now          func() chronotime.Time
	// OpenGateway defaults to actual kubectl proxy startup, never an old daemon.
	OpenGateway func(context.Context, *k8s.Kubectl, k8s.ProxyMode, k8s.ProxyOptions) (*k8s.KubeProxy, error)
	Warn        func(error)
}
type Collector struct {
	sleep    func(context.Context, time.Duration) error
	store    *state.Store
	factory  KubectlFactory
	sink     k8s.MonitorSink
	events   *events.Bus
	cache    *DashboardCache
	counters *CounterState
	latest   *LatestSnapshots
	schema   *SchemaService
	options  CollectorOptions
}

func NewCollector(o CollectorOptions) (*Collector, error) {
	if o.Store == nil || o.Factory == nil || o.Sink == nil || o.Events == nil || o.Cache == nil || o.Counters == nil || o.Latest == nil {
		return nil, core.Error{Kind: core.Internal, Detail: "Kubernetes collector requires store, factory, sink, events and shared monitoring state"}
	}
	if o.Now == nil {
		o.Now = chronotime.Now
	}
	if o.OpenGateway == nil {
		o.OpenGateway = k8s.StartProxy
	}
	return &Collector{sleep: monitorSleep, store: o.Store, factory: o.Factory, sink: o.Sink, events: o.Events, cache: o.Cache, counters: o.Counters, latest: o.Latest, schema: NewSchemaService(o.Sink, SchemaOptions{Warn: o.Warn}), options: o}, nil
}

// LoopState is exclusively borrowed by one active cycle. Close it after that
// cycle returns (cancel the cycle context first when stopping its owner).
type LoopState struct {
	Gateway       *k8s.KubeProxy
	Forwards      *ForwardPool
	transport     *transportDecision
	eventRV       map[string]string
	statusFullAt  *time.Time
	ctx           context.Context
	cancel        context.CancelFunc
	gatewayCancel context.CancelFunc
	closeOnce     sync.Once
}

func NewLoopState(options k8s.ForwardOptions) *LoopState {
	ctx, cancel := context.WithCancel(context.Background())
	return &LoopState{Forwards: NewForwardPool(options), eventRV: map[string]string{}, ctx: ctx, cancel: cancel}
}
func (s *LoopState) dropGateway() {
	if s.gatewayCancel != nil {
		s.gatewayCancel()
		s.gatewayCancel = nil
	}
	if s.Gateway != nil {
		s.Gateway.Close()
		s.Gateway = nil
	}
}
func (s *LoopState) Close() {
	s.closeOnce.Do(func() { s.cancel(); s.dropGateway(); s.Forwards.Close() })
}
func (c *Collector) warn(e error) {
	if e != nil && c.options.Warn != nil {
		c.options.Warn(e)
	}
}
func (c *Collector) ensureGateway(ctx context.Context, s *LoopState, k *k8s.Kubectl) *k8s.KubeProxy {
	if s.Gateway != nil && !s.Gateway.UsableFor(k) {
		s.dropGateway()
	}
	if s.Gateway != nil {
		return s.Gateway
	}
	lifetime, cancel := context.WithCancel(s.ctx)
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { cancel(); close(done) })
	gateway, e := c.options.OpenGateway(lifetime, k, k8s.ProxyMonitor, c.options.ProxyOptions)
	if !stop() {
		<-done
	}
	if e == nil && ctx.Err() != nil {
		e = ctx.Err()
	}
	if e != nil {
		cancel()
		if gateway != nil {
			gateway.Close()
		}
		c.warn(e)
		return nil
	}
	s.Gateway = gateway
	s.gatewayCancel = cancel
	return gateway
}

// bufferedMap preserves futures::StreamExt::buffered admission and result
// order: later completed slots do not admit more work ahead of the head slot.
func bufferedMap[T, R any](input []T, concurrency int, fn func(T) R) []R {
	concurrency = max(concurrency, 1)
	out := make([]R, len(input))
	ready := make([]chan R, len(input))
	start := func(i int) { ready[i] = make(chan R, 1); go func() { ready[i] <- fn(input[i]) }() }
	for i := 0; i < min(concurrency, len(input)); i++ {
		start(i)
	}
	for i := range input {
		out[i] = <-ready[i]
		if next := i + concurrency; next < len(input) {
			start(next)
		}
	}
	return out
}
func (c *Collector) actionHints(ctx context.Context, cluster string, now chronotime.Time) []ActionHint {
	from, e := now.CheckedAdd(chronotime.DeltaFromDuration(-5 * time.Minute))
	if e != nil {
		return []ActionHint{}
	}
	limit := int64(200)
	rows, e := audit.New(c.store).List(ctx, audit.AuditLogQuery{From: &from, Limit: &limit})
	if e != nil {
		c.warn(e)
		return []ActionHint{}
	}
	out := []ActionHint{}
	for _, r := range rows {
		if !strings.HasPrefix(r.Action, "k8s.action.") || r.Target == nil || *r.Target != cluster || r.Detail == nil {
			continue
		}
		detail, e := decodeValue(*r.Detail)
		if e != nil {
			continue
		}
		name, ok := rowString(detail, "name")
		if !ok {
			continue
		}
		kind, _ := rowString(detail, "kind")
		workload := name
		if kind == "pods" || kind == "pod" {
			for i := 0; i < 2; i++ {
				at := strings.LastIndexByte(workload, '-')
				if at < 0 {
					break
				}
				workload = workload[:at]
			}
		}
		namespace, _ := rowString(detail, "ns")
		actor := "otto"
		if r.UserID != nil {
			actor = *r.UserID
		}
		out = append(out, ActionHint{Namespace: namespace, Workload: workload, At: r.TS, Actor: actor})
	}
	return out
}

type scrapedPod struct {
	ok                  bool
	parseErrors, capped uint32
	ndjson, version     string
	samples             []Sample
}

func (c *Collector) scrapePod(ctx context.Context, k *k8s.Kubectl, gw k8s.Gateway, pool *ForwardPool, cluster string, used TransportUsed, cfg Config, pod PodSnap, now chronotime.Time) scrapedPod {
	grouped, unresolved := GroupByPort(cfg.Probes, pod.FirstPort)
	out := scrapedPod{parseErrors: uint32(len(unresolved)), samples: []Sample{}}
	podLabels := map[string]string{}
	perProbe := []Parsed{}
	ports := make([]uint16, 0, len(grouped))
	for port := range grouped {
		ports = append(ports, port)
	}
	sort.Slice(ports, func(i, j int) bool { return ports[i] < ports[j] })
	for _, port := range ports {
		probes := grouped[port]
		results := FetchPooled(ctx, k, gw, pool, used, ScrapeTarget{Namespace: pod.Namespace, Pod: pod.Name, Port: port}, probes, k8s.ForwardOptions{Environment: c.options.ProxyOptions.Environment})
		for i, r := range results {
			probe := probes[i]
			if r.Err != nil {
				c.warn(r.Err)
				out.parseErrors++
				if probe.Format == Health {
					perProbe = append(perProbe, ParseHealth(0))
				}
				continue
			}
			parsed := emptyParsed()
			switch probe.Format {
			case Prometheus:
				if r.Result.Status >= 200 && r.Result.Status < 300 {
					parsed = ParsePrometheus(r.Result.Body, probe.Include, probe.Exclude, int(cfg.SeriesCap))
					parsed.Samples = CollapseLabelsWith(parsed.Samples, cfg.RequestLabels)
				} else {
					parsed.ParseErrors = 1
				}
			case JSON:
				if r.Result.Status >= 200 && r.Result.Status < 300 {
					parsed = ParseJSON(r.Result.Body, probe.Mappings)
				} else {
					parsed.ParseErrors = 1
				}
			case Health:
				parsed = ParseHealth(r.Result.Status)
			}
			out.ok = true
			out.parseErrors += parsed.ParseErrors
			if parsed.Capped {
				out.capped++
			}
			for k, v := range parsed.Labels {
				podLabels[k] = v
			}
			perProbe = append(perProbe, parsed)
		}
	}
	container := ""
	if keys := sortedKeys(pod.Containers); len(keys) > 0 {
		container = keys[0]
	}
	var nd strings.Builder
	for _, parsed := range perProbe {
		nd.WriteString(SamplesNDJSON(cluster, now, pod, container, parsed.Samples, podLabels))
		for _, sample := range parsed.Samples {
			labels := map[string]string{}
			for k, v := range podLabels {
				labels[k] = v
			}
			for k, v := range sample.Labels {
				labels[k] = v
			}
			sample.Labels = labels
			out.samples = append(out.samples, sample)
		}
	}
	out.ndjson = nd.String()
	out.version = podLabels["version"]
	return out
}
func (c *Collector) RunCycle(ctx context.Context, cluster k8s.Cluster, cfg Config, previous Snapshot, previousAt *chronotime.Time) CycleOutcome {
	s := NewLoopState(k8s.ForwardOptions{Environment: c.options.ProxyOptions.Environment})
	defer s.Close()
	return c.RunCycleWith(ctx, cluster, cfg, previous, previousAt, s)
}
func (c *Collector) RunCycleWith(ctx context.Context, cluster k8s.Cluster, cfg Config, previous Snapshot, previousAt *chronotime.Time, s *LoopState) CycleOutcome {
	started := time.Now()
	now := c.options.Now()
	status := k8s.EmptyMonitorStatus(cluster.ID)
	stamp := timestampMillis(now)
	status.LastCycleAt = &stamp
	status.Snapshot = []byte("null")
	failed := func(detail string) CycleOutcome {
		status.LastError = detail
		status.CycleMS = time.Since(started).Milliseconds()
		return CycleOutcome{Status: status, Unreachable: true}
	}
	k, e := c.factory.KubectlFor(ctx, cluster)
	if e != nil {
		return failed(e.Error())
	}
	namespaces := cfg.EffectiveNamespaces(cluster.DefaultNamespace)
	type sweep struct {
		snapshot Snapshot
		err      error
	}
	swept := bufferedMap(namespaces, 4, func(ns string) sweep {
		out, e := k.Run(ctx, "get", "pods", "-n", ns, "-o", "json")
		if e != nil {
			return sweep{err: e}
		}
		list, e := k8s.ParseJSON(out.Stdout)
		if e != nil {
			return sweep{err: e}
		}
		return sweep{snapshot: SnapshotFromPodList(list)}
	})
	current := Snapshot{}
	for i, result := range swept {
		if result.err != nil {
			return failed(fmt.Sprintf("list pods in %s: %v", namespaces[i], result.err))
		}
		for key, p := range result.snapshot {
			current[key] = p
		}
	}
	status.PodsSeen = int64(len(current))
	full := len(previous) == 0 || s.statusFullAt == nil || time.Since(*s.statusFullAt) >= statusHeartbeat
	if full {
		at := time.Now()
		s.statusFullAt = &at
	}
	var samplesND strings.Builder
	for _, key := range sortedKeys(current) {
		p := current[key]
		var old *PodSnap
		if v, ok := previous[key]; ok {
			old = &v
		}
		if !full && !StatusChanged(p, old) {
			continue
		}
		container := ""
		if keys := sortedKeys(p.Containers); len(keys) > 0 {
			container = keys[0]
		}
		samplesND.WriteString(SamplesNDJSON(cluster.ID, now, p, container, StatusSamples(p, now), nil))
	}
	gateway := c.ensureGateway(ctx, s, k)
	var gw k8s.Gateway
	if gateway != nil {
		gw = gateway
	}
	type eventResult struct {
		value NamespaceEvents
		err   error
	}
	listed := bufferedMap(namespaces, 4, func(ns string) eventResult {
		var rv *string
		if value, ok := s.eventRV[ns]; ok {
			rv = &value
		}
		v, e := NamespaceEventHints(ctx, k, gw, ns, rv, previousAt)
		return eventResult{v, e}
	})
	eventHints := []EventHint{}
	eventRV := map[string]string{}
	for i, r := range listed {
		if r.err != nil {
			c.warn(r.err)
			continue
		}
		eventHints = append(eventHints, r.value.Hints...)
		if r.value.ResourceVersion != nil {
			eventRV[namespaces[i]] = *r.value.ResourceVersion
		}
	}
	msState := "disabled"
	msNamespaces := []string{}
	if cfg.MetricsServer {
		msState = "absent"
		msNamespaces = namespaces
	}
	type metricResult struct {
		pods []k8s.PodMetrics
		err  error
	}
	metrics := bufferedMap(msNamespaces, 4, func(ns string) metricResult {
		pods, e := NamespaceMetrics(ctx, k, gw, ns)
		return metricResult{pods, e}
	})
	wideSamples := map[string][]Sample{}
	var forbidden *string
	gatewayRejected := false
	for _, r := range metrics {
		if r.err == nil {
			msState = "ok"
			for _, pm := range r.pods {
				key := SnapKey(pm.Namespace, pm.Name)
				p, ok := current[key]
				if !ok {
					continue
				}
				containers := make([][2]int64, 0, len(pm.Containers))
				for _, container := range pm.Containers {
					containers = append(containers, [2]int64{container.CPUMillicores, container.MemBytes})
				}
				samples := MetricsServerSamples(containers)
				samplesND.WriteString(SamplesNDJSON(cluster.ID, now, p, "", samples, nil))
				wideSamples[key] = append(wideSamples[key], samples...)
			}
		} else if ce, ok := r.err.(core.Error); ok && ce.Kind == core.Forbidden {
			if forbidden == nil {
				v := ce.Detail
				forbidden = &v
			}
		} else if ok && ce.Kind == core.Unauthorized {
			gatewayRejected = true
		} else {
			c.warn(r.err)
		}
	}
	status.MetricsServer = metricsServerState(msState, forbidden, gatewayRejected)
	targets := []PodSnap{}
	for _, key := range sortedKeys(current) {
		p := current[key]
		if p.Phase == "Running" && !p.Deleting && !IsExcluded(cfg.Exclusions, PodRef{Namespace: p.Namespace, Name: p.Name, WorkloadKind: p.WorkloadKind, Workload: p.Workload, Labels: p.Labels}) {
			targets = append(targets, p)
		}
	}
	var parseErrors, capped uint32
	versions := map[string]string{}
	var used *TransportUsed
	if len(cfg.Probes) > 0 && len(targets) > 0 {
		probe := cfg.Probes[0]
		proxyGW := gw
		if cfg.Transport == PortForward {
			proxyGW = nil
		}
		transport := cachedTransport(s.transport, cfg.Transport, time.Now())
		if transport == nil {
			sniff := []ScrapeTarget{}
			for _, p := range SniffSample(targets) {
				port := uint16(80)
				if p.FirstPort != nil {
					port = *p.FirstPort
				}
				if probe.Port != nil {
					port = *probe.Port
				}
				sniff = append(sniff, ScrapeTarget{p.Namespace, p.Name, port})
			}
			value, conclusive := PickTransportMulti(ctx, k, proxyGW, cfg.Transport, sniff, probe.Path)
			transport = &value
			if conclusive {
				rememberTransport(&s.transport, cfg.Transport, value, time.Now())
			}
		}
		used = transport
		status.TransportUsed = string(*transport)
		if *transport == UsedPortForward {
			s.Forwards.BeginCycle()
		}
		results := bufferedMap(targets, int(min(MaxConcurrency, max(1, cfg.Concurrency))), func(p PodSnap) scrapedPod {
			return c.scrapePod(ctx, k, proxyGW, s.Forwards, cluster.ID, *transport, cfg, p, now)
		})
		for i, r := range results {
			key := SnapKey(targets[i].Namespace, targets[i].Name)
			if r.ok {
				status.PodsScraped++
			} else {
				status.PodsFailed++
			}
			parseErrors += r.parseErrors
			capped += r.capped
			samplesND.WriteString(r.ndjson)
			wideSamples[key] = append(wideSamples[key], r.samples...)
			versions[key] = r.version
		}
		if status.PodsScraped == 0 && status.PodsFailed > 0 {
			s.transport = nil
		}
	}
	if used != nil && *used == UsedPortForward {
		live := map[[2]string]bool{}
		for _, p := range targets {
			live[[2]string{p.Namespace, p.Name}] = true
		}
		s.Forwards.Retain(func(ns, pod string, _ uint16) bool { return live[[2]string{ns, pod}] })
		s.Forwards.ReapIdle(2 * time.Duration(max(cfg.IntervalSecs, MinInterval)) * time.Second)
	} else {
		s.Forwards.Clear()
	}
	s.eventRV = eventRV
	if gatewayRejected {
		s.dropGateway()
	}
	for key, version := range versions {
		p := current[key]
		p.Version = version
		current[key] = p
	}
	for key, p := range current {
		if p.Version == "" {
			if old, ok := previous[key]; ok {
				p.Version = old.Version
				current[key] = p
			}
		}
	}
	actions := c.actionHints(ctx, cluster.ID, now)
	classified := Classify(previous, current, eventHints, actions, now)
	classified = append(classified, VersionChanges(previous, current, now)...)
	eventND := EventsNDJSON(cluster.ID, now, classified, eventHints, current)
	seeded := false
	c.counters.WithCounters(cluster.ID, func(counter *Counters) { seeded = counter.Seeded })
	if !seeded {
		rows, _ := c.sink.QueryRows(ctx, SeedSQL(cluster.ID))
		c.counters.WithCounters(cluster.ID, func(counter *Counters) { SeedFromRows(counter, rows); counter.Seeded = true })
	}
	wideND := c.counters.CycleNDJSON(cluster.ID, now, current, wideSamples)
	sampleText := samplesND.String()
	samplesWritten, eventsWritten := strings.Count(sampleText, "\n"), strings.Count(eventND, "\n")
	writeError := ""
	if samplesWritten > 0 {
		if e := c.sink.InsertNDJSON(ctx, "k8s_samples", sampleText); e != nil {
			writeError = "write samples: " + e.Error()
		}
	}
	if wideND != "" {
		if e := c.sink.InsertNDJSON(ctx, PodCycleTable, wideND); e != nil {
			writeError = "write pod rows: " + e.Error()
		}
	}
	if eventsWritten > 0 {
		if e := c.sink.InsertNDJSON(ctx, "k8s_events", eventND); e != nil {
			writeError = "write events: " + e.Error()
		}
	}
	if samplesWritten+eventsWritten > 0 || wideND != "" {
		c.cache.BumpGeneration()
	}
	status.CycleMS = time.Since(started).Milliseconds()
	if writeError != "" {
		status.LastError = writeError
	} else {
		ok := timestampMillis(now)
		status.LastOKAt = &ok
		notes := []string{}
		if parseErrors > 0 {
			notes = append(notes, fmt.Sprintf("%d parse error(s)", parseErrors))
		}
		if capped > 0 {
			notes = append(notes, fmt.Sprintf("series_capped on %d probe(s)", capped))
		}
		intervalMS := int64(max(cfg.IntervalSecs, MinInterval)) * 1000
		if used != nil && *used == UsedPortForward {
			if len(targets) > s.Forwards.Cap() {
				notes = append(notes, fmt.Sprintf("port-forward: %d pods rotate through a pool of %d", len(targets), s.Forwards.Cap()))
			}
			if status.CycleMS > intervalMS {
				notes = append(notes, fmt.Sprintf("port-forward transport: cycle took %d s, longer than the %d s interval", status.CycleMS/1000, intervalMS/1000))
			}
		}
		status.LastError = strings.Join(notes, "; ")
	}
	return CycleOutcome{Status: status, Snapshot: &current, SamplesWritten: samplesWritten, EventsWritten: eventsWritten}
}
