package monitor

// Source monitor/http.rs handler bodies. The HTTP extractor/admission layer is
// separate; these methods still perform all local per-resource checks.
import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/audit"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/k8s"
	"otto/internal/state"
	"sort"
	"strings"
)

type DashboardOptions struct {
	Store                  *state.Store
	Factory                KubectlFactory
	Sink                   k8s.MonitorSink
	Cache                  *DashboardCache
	Latest                 *LatestSnapshots
	Collector              *Collector
	ForwardOptions         k8s.ForwardOptions
	Now                    func() chronotime.Time
	PrepareEventProjection k8s.PrepareMonitorEventProjection
}
type DashboardService struct {
	o        DashboardOptions
	repo     *k8s.MonitorRepo
	clusters *k8s.ClustersRepo
	security *k8s.Access
	health   *HealthService
}

func NewDashboardService(o DashboardOptions) (*DashboardService, error) {
	if o.Store == nil || o.Factory == nil || o.Cache == nil || o.Latest == nil {
		return nil, errors.New("Kubernetes dashboard requires actual store/factory and shared cache/latest snapshots")
	}
	if o.Sink != nil && o.Collector == nil {
		return nil, errors.New("Kubernetes dashboard with a sink requires its actual collector")
	}
	if o.Now == nil {
		o.Now = chronotime.Now
	}
	return &DashboardService{o, k8s.NewMonitorRepo(o.Store), k8s.NewClustersRepo(o.Store), k8s.NewAccess(o.Store), NewHealthService(o.Sink, o.Cache, o.Now)}, nil
}

type WindowQuery struct{ Window, NS *string }
type DashboardSeriesQuery struct {
	Metric                string
	Workload, Pod, Window *string
	Step                  *uint32
	NS                    *string
}
type DashboardEventsQuery = k8s.MonitorEventsQuery
type TestRequest struct {
	NS  *string `json:"ns"`
	Pod *string `json:"pod"`
}

func jsonObject(v any) map[string]any {
	raw, e := json.Marshal(v)
	if e != nil {
		return nil
	}
	x, e := decodeValue(raw)
	if e != nil {
		return nil
	}
	m, _ := x.(map[string]any)
	return m
}
func (s *DashboardService) load(ctx context.Context, id string) (k8s.Cluster, Config, *k8s.MonitorStatusRow, error) {
	c, e := s.clusters.Get(ctx, id)
	if e != nil {
		return c, Config{}, nil, e
	}
	row, e := s.repo.GetConfig(ctx, id)
	if e != nil {
		return c, Config{}, nil, e
	}
	cfg := DefaultConfig()
	if row != nil {
		cfg = FromRow(*row)
	}
	status, e := s.repo.GetStatusMeta(ctx, id)
	return c, cfg, status, e
}
func configResponse(cfg Config, status *k8s.MonitorStatusRow) HealthDigest {
	presets := []any{}
	for _, p := range Presets() {
		presets = append(presets, map[string]any{"id": p.ID, "title": p.Title, "probes": p.Probes})
	}
	return HealthDigest{"config": cfg, "status": status, "presets": presets}
}
func (s *DashboardService) GetConfig(ctx context.Context, user identity.User, id string) (HealthDigest, error) {
	if e := s.security.Check(ctx, user, id, "discover", nil); e != nil {
		return nil, e
	}
	_, cfg, status, e := s.load(ctx, id)
	return configResponse(cfg, status), e
}
func (s *DashboardService) PutConfig(ctx context.Context, user identity.User, id string, cfg Config) (HealthDigest, error) {
	if e := RequireConfigure(ctx, s.o.Store, user, id); e != nil {
		return nil, e
	}
	c, e := s.clusters.Get(ctx, id)
	if e != nil {
		return nil, e
	}
	if e = cfg.Validate(c.DefaultNamespace); e != nil {
		return nil, e
	}
	if cfg.Enabled && (s.o.Sink == nil || !s.o.Sink.Available()) {
		return nil, core.Error{Kind: core.Conflict, Detail: "monitoring needs the usage engine (embedded ClickHouse); enable it under Settings → Usage first"}
	}
	row, e := s.repo.UpsertConfig(ctx, ToRow(id, cfg))
	if e != nil {
		return nil, e
	}
	s.audit(ctx, user, "k8s.monitor.update", id, map[string]any{"cluster": c.Name, "enabled": cfg.Enabled, "interval_secs": cfg.IntervalSecs, "probes": len(cfg.Probes), "exclusions": len(cfg.Exclusions), "transport": cfg.Transport})
	status, e := s.repo.GetStatusMeta(ctx, id)
	return configResponse(FromRow(row), status), e
}
func (s *DashboardService) audit(ctx context.Context, user identity.User, action, id string, detail any) {
	raw := json.RawMessage(valueText(detail))
	_, _ = audit.New(s.o.Store).Insert(ctx, audit.NewAuditEntry{UserID: &user.ID, Action: action, Target: &id, Detail: &raw})
}
func (s *DashboardService) available() error {
	if s.o.Sink == nil || !s.o.Sink.Available() {
		return core.Error{Kind: core.Conflict, Detail: "usage engine (ClickHouse) is not available"}
	}
	return nil
}
func (s *DashboardService) snapshot(ctx context.Context, id string, status *k8s.MonitorStatusRow) Snapshot {
	if status == nil {
		return Snapshot{}
	}
	return *s.o.Latest.Load(ctx, s.repo, id, status.LastCycleAt)
}
func (s *DashboardService) RunNow(ctx context.Context, user identity.User, id string) (k8s.MonitorStatusRow, error) {
	if e := RequireConfigure(ctx, s.o.Store, user, id); e != nil {
		return k8s.MonitorStatusRow{}, e
	}
	c, cfg, status, e := s.load(ctx, id)
	if e != nil {
		return k8s.MonitorStatusRow{}, e
	}
	if e = cfg.Validate(c.DefaultNamespace); e != nil {
		return k8s.MonitorStatusRow{}, e
	}
	if e = s.available(); e != nil {
		return k8s.MonitorStatusRow{}, e
	}
	if e = s.o.Collector.schema.Ensure(ctx, cfg.RetentionDays); e != nil {
		return k8s.MonitorStatusRow{}, e
	}
	previous := s.snapshot(ctx, id, status)
	var previousAt *chronotime.Time
	if status != nil && status.LastCycleAt != nil {
		if t, e := chronotime.ParseRFC3339(*status.LastCycleAt); e == nil {
			previousAt = &t
		}
	}
	out := s.o.Collector.RunCycle(ctx, c, cfg, previous, previousAt)
	if e = PersistOutcome(ctx, s.repo, s.o.Latest, out); e != nil {
		return k8s.MonitorStatusRow{}, e
	}
	return out.Status, nil
}
func (s *DashboardService) TestProbes(ctx context.Context, user identity.User, id string, req TestRequest) (HealthDigest, error) {
	if e := RequireConfigure(ctx, s.o.Store, user, id); e != nil {
		return nil, e
	}
	if _, e := k8s.NamespaceScope(req.NS); e != nil {
		return nil, e
	}
	if req.Pod != nil && strings.TrimSpace(*req.Pod) != "" {
		if e := k8s.ValidateName("pod", *req.Pod); e != nil {
			return nil, e
		}
	}
	c, cfg, _, e := s.load(ctx, id)
	if e != nil {
		return nil, e
	}
	if len(cfg.Probes) == 0 {
		return nil, core.Error{Kind: core.Invalid, Detail: "no probes configured"}
	}
	namespaces := cfg.EffectiveNamespaces(c.DefaultNamespace)
	var ns string
	if req.NS != nil && strings.TrimSpace(*req.NS) != "" {
		ns = *req.NS
	} else if len(namespaces) > 0 {
		ns = namespaces[0]
	} else {
		return nil, core.Error{Kind: core.Invalid, Detail: "namespace is required"}
	}
	k, e := s.o.Factory.KubectlFor(ctx, c)
	if e != nil {
		return nil, e
	}
	list, e := k.JSON(ctx, "get", "pods", "-n", ns, "-o", "json")
	if e != nil {
		return nil, e
	}
	snap := SnapshotFromPodList(list)
	var pod PodSnap
	found := false
	if req.Pod != nil && strings.TrimSpace(*req.Pod) != "" {
		pod, found = snap[SnapKey(ns, *req.Pod)]
		if !found {
			return nil, core.Error{Kind: core.NotFound, Detail: "pod " + ns + "/" + *req.Pod}
		}
	} else {
		for _, key := range sortedKeys(snap) {
			p := snap[key]
			if p.Phase == "Running" && !p.Deleting && !IsExcluded(cfg.Exclusions, PodRef{Namespace: p.Namespace, Name: p.Name, WorkloadKind: p.WorkloadKind, Workload: p.Workload, Labels: p.Labels}) {
				pod = p
				found = true
				break
			}
		}
		if !found {
			return nil, core.Error{Kind: core.NotFound, Detail: "no running, non-excluded pod in " + ns}
		}
	}
	metricsServer := "disabled"
	if cfg.MetricsServer {
		_, err := k8s.PodMetricsFor(ctx, k, &ns)
		var ce core.Error
		switch {
		case err == nil:
			metricsServer = "ok"
		case errors.As(err, &ce) && ce.Kind == core.Forbidden:
			metricsServer = "forbidden: " + ce.Detail
		default:
			metricsServer = "absent"
		}
	}
	first := cfg.Probes[0]
	port := uint16(80)
	if pod.FirstPort != nil {
		port = *pod.FirstPort
	}
	if first.Port != nil {
		port = *first.Port
	}
	used := PickTransport(ctx, k, cfg.Transport, ScrapeTarget{pod.Namespace, pod.Name, port}, first.Path)
	groups, unresolved := GroupByPort(cfg.Probes, pod.FirstPort)
	out := []any{}
	for _, name := range unresolved {
		out = append(out, map[string]any{"name": name, "ok": false, "error": "no port: the probe has none and the container declares none"})
	}
	ports := make([]int, 0, len(groups))
	for p := range groups {
		ports = append(ports, int(p))
	}
	sort.Ints(ports)
	for _, p := range ports {
		probes := groups[uint16(p)]
		results := Fetch(ctx, k, used, ScrapeTarget{pod.Namespace, pod.Name, uint16(p)}, probes, s.o.ForwardOptions)
		for i, result := range results {
			probe := probes[i]
			if result.Err != nil {
				out = append(out, map[string]any{"name": probe.Name, "ok": false, "port": p, "error": result.Err.Error()})
				continue
			}
			r := result.Result
			var parsed Parsed
			switch probe.Format {
			case Prometheus:
				parsed = ParsePrometheus(r.Body, probe.Include, probe.Exclude, int(cfg.SeriesCap))
			case JSON:
				parsed = ParseJSON(r.Body, probe.Mappings)
			case Health:
				parsed = ParseHealth(r.Status)
			}
			samples := []any{}
			for _, sample := range parsed.Samples[:min(50, len(parsed.Samples))] {
				samples = append(samples, map[string]any{"metric": sample.Metric, "labels": sample.Labels, "value": sample.Value})
			}
			chars := []rune(r.Body)
			out = append(out, map[string]any{"name": probe.Name, "ok": r.Status >= 200 && r.Status < 300, "status": r.Status, "ms": r.MS, "port": p, "samples": samples, "sample_count": len(parsed.Samples), "labels": parsed.Labels, "parse_errors": parsed.ParseErrors, "capped": parsed.Capped, "body_preview": string(chars[:min(400, len(chars))])})
		}
	}
	return HealthDigest{"namespace": pod.Namespace, "pod": pod.Name, "workload": pod.Workload, "transport": used, "metrics_server": metricsServer, "probes": out}, nil
}
func cycleKey(status *k8s.MonitorStatusRow) string {
	if status != nil && status.LastCycleAt != nil {
		return *status.LastCycleAt
	}
	return ""
}
func (s *DashboardService) cachedCycle(ctx context.Context, key, cycle string, compute func() (HealthDigest, error)) (HealthDigest, error) {
	if v, ok := s.o.Cache.Get(key, cycle); ok {
		return v.(HealthDigest), nil
	}
	release, e := s.o.Cache.Flight(ctx, key)
	if e != nil {
		return nil, e
	}
	defer release()
	if v, ok := s.o.Cache.Get(key, cycle); ok {
		return v.(HealthDigest), nil
	}
	v, e := compute()
	if e == nil {
		s.o.Cache.Put(key, cycle, v)
	}
	return v, e
}
func checkIdent(name string, v *string) error                { return k8s.CheckMonitorIdent(name, v) }
func selectedNamespaces(scope NSScope, ns *string) *[]string { return scope.SelectNamespaces(ns) }
func saturatingTriple(n uint32) uint32 {
	if n > ^uint32(0)/3 {
		return ^uint32(0)
	}
	return n * 3
}
