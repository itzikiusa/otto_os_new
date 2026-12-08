package monitor

// Source: monitor/fleet.rs handler bodies and shared cache. Fleet only queries
// the actual usage sink and registry metadata; it never contacts a cluster.
import (
	"context"
	"encoding/json"
	"fmt"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"math"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/k8s"
	"otto/internal/rusthash"
	"otto/internal/state"
	"sort"
	"strings"
	"sync"
	"time"
)

type FleetQuery struct {
	Window   *string     `json:"window"`
	Cluster  *string     `json:"cluster"`
	NS       *string     `json:"ns"`
	Workload *string     `json:"workload"`
	Pod      *string     `json:"pod"`
	Group    *string     `json:"group"`
	Sort     *string     `json:"sort"`
	Dir      *string     `json:"dir"`
	Limit    *uint32     `json:"limit"`
	Offset   *uint32     `json:"offset"`
	Metric   *string     `json:"metric"`
	Metrics  *string     `json:"metrics"`
	By       *string     `json:"by"`
	Step     *uint32     `json:"step"`
	Class    *string     `json:"class"`
	Scope    *FleetScope `json:"-"`
}

// Unlike request deserialization, cache identity includes the server-only
// scope. Values, not pointer addresses, identify equal queries.
func (q FleetQuery) cacheIdentity() string {
	type query FleetQuery
	b, e := json.Marshal(struct {
		Query query
		Scope *FleetScope
	}{query(q), q.Scope})
	if e != nil {
		panic(e)
	}
	return string(b)
}

type FleetOptions struct {
	Store *state.Store
	Sink  k8s.MonitorSink
	Cache *DashboardCache

	// Now supplies the observation time for fleet spans; nil keeps the real clock.
	Now func() time.Time
}
type FleetService struct {
	store   *state.Store
	sink    k8s.MonitorSink
	cache   *DashboardCache
	queries *QueryService
	now     func() time.Time
}

func NewFleetService(o FleetOptions) (*FleetService, error) {
	if o.Store == nil || o.Cache == nil {
		return nil, core.Error{Kind: core.Internal, Detail: "Kubernetes fleet requires store and shared cache"}
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return &FleetService{o.Store, o.Sink, o.Cache, NewQueryService(o.Sink, o.Cache), o.Now}, nil
}
func (s *FleetService) requireSink() error {
	if s.sink == nil || !s.sink.Available() {
		return core.Error{Kind: core.Conflict, Detail: "usage engine (ClickHouse) is not available"}
	}
	return nil
}
func (s *FleetService) scoped(ctx context.Context, user identity.User, q FleetQuery) (FleetQuery, error) {
	q.Scope = nil
	if user.IsRoot && !user.Disabled {
		return q, nil
	}
	scope := FleetScope{}
	ev, e := k8s.NewAccess(s.store).LoadEvaluator(ctx, user)
	if e != nil {
		return q, e
	}
	clusters, e := k8s.NewClustersRepo(s.store).List(ctx)
	if e != nil {
		return q, e
	}
	for _, c := range clusters {
		allowed, e := MetricsScopeWith(ctx, ev, c.ID)
		if e != nil {
			return q, e
		}
		if allowed == nil {
			continue
		}
		if allowed.Kind == NSAll {
			scope = append(scope, FleetScopeEntry{Cluster: c.ID})
		} else if len(allowed.Namespaces) > 0 {
			scope = append(scope, FleetScopeEntry{Cluster: c.ID, Namespaces: allowed.NamespaceList()})
		}
	}
	sort.Slice(scope, func(i, j int) bool { return scope[i].Cluster < scope[j].Cluster })
	q.Scope = &scope
	return q, nil
}
func (s *FleetService) clusterNames(ctx context.Context) map[string]any {
	names := map[string]any{}
	if clusters, e := k8s.NewClustersRepo(s.store).List(ctx); e == nil {
		for _, c := range clusters {
			var color any
			if c.Color != nil {
				color = *c.Color
			}
			names[c.ID] = map[string]any{"id": c.ID, "name": c.Name, "environment": string(c.Environment), "color": color}
		}
	}
	return names
}
func visibleFleetNames(names map[string]any, scope *FleetScope) map[string]any {
	for id := range names {
		if !fleetScopeHasCluster(scope, id) {
			delete(names, id)
		}
	}
	return names
}
func fleetRegistryStamp(names map[string]any) string {
	ids := make([]string, 0, len(names))
	for id, v := range names {
		ids = append(ids, id+"="+valueText(v))
	}
	sort.Strings(ids)
	h := rusthash.New()
	h.Usize(uint64(len(ids)))
	for _, id := range ids {
		h.Str(id)
	}
	return fmt.Sprintf("%x", h.Finish())
}
func fleetClusterJSON(names map[string]any, id string) map[string]any {
	if value, ok := names[id].(map[string]any); ok {
		return cloneDashboardValue(value).(map[string]any)
	}
	return map[string]any{"id": id, "name": id, "environment": "dev", "color": nil}
}
func queryText(v *string, fallback string) string {
	if v != nil {
		return *v
	}
	return fallback
}
func queryUint(v *uint32, fallback uint32) uint32 {
	if v != nil {
		return *v
	}
	return fallback
}
func parseFleetCommon(q FleetQuery, defaultWindow string) (string, time.Duration, FleetFilter, error) {
	label := queryText(q.Window, defaultWindow)
	window, e := ParseWindow(label)
	if e != nil {
		return "", 0, FleetFilter{}, e
	}
	f, e := ParseFleetFilter(q.Cluster, q.NS, q.Workload, q.Pod)
	if e != nil {
		return "", 0, FleetFilter{}, e
	}
	f.Scope = q.Scope
	return label, window, f, nil
}
func (s *FleetService) cached(ctx context.Context, key string, compute func() (any, error)) (any, error) {
	if v, ok := s.cache.GetFleet(key); ok {
		return v, nil
	}
	release, e := s.cache.Flight(ctx, key)
	if e != nil {
		return nil, e
	}
	defer release()
	if v, ok := s.cache.GetFleet(key); ok {
		return v, nil
	}
	generation := s.cache.Generation()
	v, e := compute()
	if e != nil {
		return nil, e
	}
	s.cache.PutFleet(key, generation, v)
	return v, nil
}
func (s *FleetService) prepare(ctx context.Context, user identity.User, q FleetQuery) (FleetQuery, map[string]any, string, error) {
	q, e := s.scoped(ctx, user, q)
	if e != nil {
		return q, nil, "", e
	}
	names := visibleFleetNames(s.clusterNames(ctx), q.Scope)
	return q, names, fleetRegistryStamp(names), nil
}
func (s *FleetService) cachedBody(ctx context.Context, kind string, user identity.User, q FleetQuery, body func(FleetQuery, map[string]any) (HealthDigest, error)) (HealthDigest, error) {
	q, names, stamp, e := s.prepare(ctx, user, q)
	if e != nil {
		return nil, e
	}
	v, e := s.cached(ctx, "fleet:"+kind+":"+q.cacheIdentity()+":"+stamp, func() (any, error) { return body(q, names) })
	if e != nil {
		return nil, e
	}
	return v.(HealthDigest), nil
}
func fleetU64(v float64) uint64 {
	if math.IsNaN(v) || v <= 0 {
		return 0
	}
	if v >= float64(^uint64(0)) {
		return ^uint64(0)
	}
	return uint64(v)
}
func fleetRowString(row any, key string) string { v, _ := rowString(row, key); return v }
func fleetRowNumber(row any, key string) float64 {
	v, _ := row.(map[string]any)
	return queryNumber(v[key])
}
func (s *FleetService) Filters(ctx context.Context, user identity.User, q FleetQuery) (HealthDigest, error) {
	return s.cachedBody(ctx, "filters", user, q, func(q FleetQuery, names map[string]any) (HealthDigest, error) { return s.filtersBody(ctx, q, names) })
}
func (s *FleetService) filtersBody(ctx context.Context, q FleetQuery, names map[string]any) (HealthDigest, error) {
	label, window, f, e := parseFleetCommon(q, "24h")
	if e != nil {
		return nil, e
	}
	if e = s.requireSink(); e != nil {
		return nil, e
	}
	rows, e := s.sink.QueryRows(ctx, FleetFiltersSQL(window))
	if e != nil {
		return nil, e
	}
	clusters := map[string]uint64{}
	namespaces := map[[2]string]bool{}
	workloads := map[[3]string]bool{}
	for _, r := range rows {
		c, n, w := fleetRowString(r, "cluster_id"), fleetRowString(r, "namespace"), fleetRowString(r, "workload")
		if !FleetScopeAllows(f.Scope, c, n) {
			continue
		}
		clusters[c] += fleetU64(fleetRowNumber(r, "n"))
		namespaces[[2]string{c, n}] = true
		workloads[[3]string{c, n, w}] = true
	}
	for id := range names {
		if _, ok := clusters[id]; !ok {
			clusters[id] = 0
		}
	}
	podsRows := []any{}
	if f.Workload != nil || f.Pod != nil || len(f.Clusters) == 1 && f.Namespace != nil {
		podsRows, _ = s.sink.QueryRows(ctx, FleetPodsSQL(f, window, 2000))
	}
	pods := make([]any, 0, len(podsRows))
	for _, r := range podsRows {
		pods = append(pods, map[string]any{"cluster_id": fleetRowString(r, "cluster_id"), "namespace": fleetRowString(r, "namespace"), "workload": fleetRowString(r, "workload"), "pod": fleetRowString(r, "pod")})
	}
	clusterRows := []any{}
	for _, id := range sortedKeys(clusters) {
		c := fleetClusterJSON(names, id)
		c["rows"] = clusters[id]
		clusterRows = append(clusterRows, c)
	}
	nsKeys := make([][2]string, 0, len(namespaces))
	for k := range namespaces {
		nsKeys = append(nsKeys, k)
	}
	sort.Slice(nsKeys, func(i, j int) bool {
		a, b := nsKeys[i], nsKeys[j]
		if a[0] != b[0] {
			return a[0] < b[0]
		}
		return a[1] < b[1]
	})
	nsRows := []any{}
	for _, k := range nsKeys {
		nsRows = append(nsRows, map[string]any{"cluster_id": k[0], "namespace": k[1]})
	}
	wlKeys := make([][3]string, 0, len(workloads))
	for k := range workloads {
		wlKeys = append(wlKeys, k)
	}
	sort.Slice(wlKeys, func(i, j int) bool {
		for n := 0; n < 3; n++ {
			if wlKeys[i][n] != wlKeys[j][n] {
				return wlKeys[i][n] < wlKeys[j][n]
			}
		}
		return false
	})
	wlRows := []any{}
	for _, k := range wlKeys {
		wlRows = append(wlRows, map[string]any{"cluster_id": k[0], "namespace": k[1], "workload": k[2]})
	}
	return HealthDigest{"window": label, "clusters": clusterRows, "namespaces": nsRows, "workloads": wlRows, "pods": pods}, nil
}

var fleetTableSortKeys = []string{"cluster", "namespace", "workload", "pod", "pods", "restarts", "oom", "crash", "probe", "churn", "mem_last", "mem_avg", "mem_max", "rps", "err_pct", "latency_ms"}

type fleetTableRow struct {
	key                                             RowKey
	pods                                            map[string]bool
	podsN                                           float64
	restarts                                        RestartCounts
	churn                                           uint32
	memLast, memAvg, memMax, rps, errRPS, latencyMS float64
	latencyKind                                     string
}

func fleetTableKey(row any, g FleetGroup) RowKey {
	k := RowKey{fleetRowString(row, "cluster_id"), fleetRowString(row, "namespace"), fleetRowString(row, "workload"), ""}
	if g == FleetPod {
		k[3] = fleetRowString(row, "pod")
	}
	return k
}
func (r *fleetTableRow) podCount() uint64 { return max(fleetU64(r.podsN), uint64(len(r.pods))) }
func compareRowKey(a, b RowKey) int {
	for i := 0; i < 4; i++ {
		if n := strings.Compare(a[i], b[i]); n != 0 {
			return n
		}
	}
	return 0
}
func (s *FleetService) Table(ctx context.Context, user identity.User, q FleetQuery) (HealthDigest, error) {
	return s.cachedBody(ctx, "table", user, q, func(q FleetQuery, names map[string]any) (HealthDigest, error) { return s.tableBody(ctx, q, names) })
}
func (s *FleetService) tableBody(ctx context.Context, q FleetQuery, names map[string]any) (HealthDigest, error) {
	label, window, f, e := parseFleetCommon(q, "24h")
	if e != nil {
		return nil, e
	}
	g, e := ParseFleetGroup(q.Group)
	if e != nil {
		return nil, e
	}
	sortKey := queryText(q.Sort, "restarts")
	if !contains(fleetTableSortKeys, sortKey) {
		return nil, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("bad sort '%s'", sortKey)}
	}
	desc := queryText(q.Dir, "desc") != "asc"
	if e = s.requireSink(); e != nil {
		return nil, e
	}
	now := s.now().Unix()
	src, group := WorkloadLevel, WorkloadLevel
	if g == FleetPod || f.Pod != nil {
		src = PodLevel
	}
	if g == FleetPod {
		group = PodLevel
	}
	parts := PlanTotal(now, int64(window/time.Second), 0)
	secs := float64(PartsSecs(parts, now))
	var totals map[RowKey]Totals
	var rst []any
	var totalsErr, rstErr error
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		totals, totalsErr = s.queries.WideTotals(ctx, parts, now, src, group, f.SQL())
	}()
	go func() { defer wg.Done(); rst, rstErr = s.sink.QueryRows(ctx, FleetRestartsSQL(f, window, g)) }()
	wg.Wait()
	if totalsErr != nil {
		return nil, totalsErr
	}
	if rstErr != nil {
		return nil, rstErr
	}
	rows := map[RowKey]*fleetTableRow{}
	ensure := func(k RowKey) *fleetTableRow {
		r := rows[k]
		if r == nil {
			r = &fleetTableRow{key: k, pods: map[string]bool{}}
			rows[k] = r
		}
		return r
	}
	for _, k := range sortedTotalKeys(totals) {
		t := totals[k]
		r := ensure(k)
		r.podsN = t.Pods
		r.memLast = t.MemLast
		if src == WorkloadLevel {
			if t.N > 0 {
				r.memAvg = t.MemSum / t.N
			}
		} else {
			r.memAvg = t.MemAvgPerPod()
		}
		r.memMax = t.MemMax
		r.rps = t.Req / secs
		r.errRPS = t.Err / secs
		r.latencyKind, r.latencyMS = t.Latency()
	}
	for _, row := range rst {
		k := fleetTableKey(row, g)
		r := ensure(k)
		r.pods[fleetRowString(row, "pod")] = true
		n := healthU32(fleetRowNumber(row, "n"))
		switch fleetRowString(row, "kind") {
		case "restart":
			r.restarts.bump(fleetRowString(row, "class"), n)
		case "churn":
			r.churn += n
		}
	}
	list := make([]*fleetTableRow, 0, len(rows))
	for _, r := range rows {
		if g == FleetPod {
			r.pods = map[string]bool{r.key[3]: true}
		}
		delete(r.pods, "")
		list = append(list, r)
	}
	number := func(r *fleetTableRow) float64 {
		switch sortKey {
		case "pods":
			return float64(r.podCount())
		case "restarts":
			return float64(r.restarts.Total())
		case "oom":
			return float64(r.restarts.OOM)
		case "crash":
			return float64(r.restarts.Crash)
		case "probe":
			return float64(r.restarts.Probe)
		case "churn":
			return float64(r.churn)
		case "mem_last":
			return r.memLast
		case "mem_avg":
			return r.memAvg
		case "mem_max":
			return r.memMax
		case "rps":
			return r.rps
		case "err_pct":
			if r.rps > 0 {
				return 100 * r.errRPS / r.rps
			}
		case "latency_ms":
			return r.latencyMS
		}
		return 0
	}
	textual := contains([]string{"cluster", "namespace", "workload", "pod"}, sortKey)
	text := func(r *fleetTableRow) string {
		switch sortKey {
		case "cluster":
			name, ok := rowString(names[r.key[0]], "name")
			if !ok {
				name = r.key[0]
			}
			return cases.Lower(language.Und).String(name)
		case "namespace":
			return r.key[1]
		case "workload":
			return r.key[2]
		case "pod":
			return r.key[3]
		}
		return ""
	}
	sort.SliceStable(list, func(i, j int) bool {
		a, b := list[i], list[j]
		order := 0
		if textual {
			order = strings.Compare(text(a), text(b))
		} else {
			av, bv := number(a), number(b)
			if av < bv {
				order = -1
			} else if av > bv {
				order = 1
			}
		}
		if order == 0 {
			order = compareRowKey(a.key, b.key)
		}
		if desc {
			order = -order
		}
		return order < 0
	})
	offset := int(queryUint(q.Offset, 0))
	limit := int(min(2000, max(1, queryUint(q.Limit, 200))))
	page := []any{}
	for _, r := range list[min(offset, len(list)):min(min(offset, len(list))+limit, len(list))] {
		pods := r.podCount()
		if g == FleetPod {
			pods = 1
		}
		errPct := 0.0
		if r.rps > 0 {
			errPct = 100 * r.errRPS / r.rps
		}
		page = append(page, map[string]any{"cluster": fleetClusterJSON(names, r.key[0]), "cluster_id": r.key[0], "namespace": r.key[1], "workload": r.key[2], "pod": r.key[3], "pods": pods, "restarts": r.restarts, "churn": r.churn, "mem_last": r.memLast, "mem_avg": r.memAvg, "mem_max": r.memMax, "rps": r.rps, "err_pct": errPct, "latency_kind": r.latencyKind, "latency_ms": r.latencyMS})
	}
	groupText := "workload"
	if g == FleetPod {
		groupText = "pod"
	}
	dir := "asc"
	if desc {
		dir = "desc"
	}
	return HealthDigest{"window": label, "group": groupText, "sort": sortKey, "dir": dir, "total": len(list), "offset": offset, "rows": page}, nil
}
func (s *FleetService) Series(ctx context.Context, user identity.User, q FleetQuery) (HealthDigest, error) {
	return s.cachedBody(ctx, "series", user, q, func(q FleetQuery, names map[string]any) (HealthDigest, error) { return s.seriesBody(ctx, q, names) })
}
func (s *FleetService) seriesBody(ctx context.Context, q FleetQuery, names map[string]any) (HealthDigest, error) {
	label, window, f, e := parseFleetCommon(q, "24h")
	if e != nil {
		return nil, e
	}
	metric, e := ParseSeriesMetric(queryText(q.Metric, "restarts"))
	if e != nil {
		return nil, e
	}
	by, e := ParseSeriesBy(q.By)
	if e != nil {
		return nil, e
	}
	secs := int64(window / time.Second)
	defaultStep := uint32(min(int64(3600), max(int64(60), secs/60)))
	step := WideStep(min(86400, max(60, queryUint(q.Step, defaultStep))), secs)
	if e = s.requireSink(); e != nil {
		return nil, e
	}
	rows, e := s.sink.QueryRows(ctx, FleetWideSeriesSQL(f, window, metric, by, step))
	if e != nil {
		return nil, e
	}
	series := map[string][]any{}
	for _, r := range rows {
		g := fleetRowString(r, "g")
		m, _ := r.(map[string]any)
		series[g] = append(series[g], map[string]any{"t": m["t"], "v": fleetRowNumber(r, "v")})
	}
	out := []any{}
	for _, key := range sortedKeys(series) {
		name := key
		if metric != FleetRestarts {
			cid, rest, hasRest := strings.Cut(key, "/")
			name = cid
			if value, ok := rowString(names[cid], "name"); ok {
				name = value
			}
			if hasRest {
				name += "/" + rest
			}
		}
		out = append(out, map[string]any{"key": key, "label": name, "points": series[key]})
	}
	byText := queryText(q.By, "cluster")
	if metric == FleetRestarts {
		byText = "class"
	}
	return HealthDigest{"window": label, "metric": string(metric), "unit": SeriesMetricUnit(metric), "by": byText, "step_secs": step, "series": out}, nil
}
func (s *FleetService) SeriesBatch(ctx context.Context, user identity.User, q FleetQuery) (HealthDigest, error) {
	q, e := s.scoped(ctx, user, q)
	if e != nil {
		return nil, e
	}
	metrics := []string{}
	for _, m := range strings.Split(queryText(q.Metrics, ""), ",") {
		m = strings.TrimSpace(m)
		if m != "" && !contains(metrics, m) {
			metrics = append(metrics, m)
		}
	}
	if len(metrics) == 0 || len(metrics) > 8 {
		return nil, core.Error{Kind: core.Invalid, Detail: "metrics must name 1–8 series metrics"}
	}
	for _, m := range metrics {
		if _, e := ParseSeriesMetric(m); e != nil {
			return nil, e
		}
	}
	names := visibleFleetNames(s.clusterNames(ctx), q.Scope)
	stamp := fleetRegistryStamp(names)
	batch, cancel := context.WithCancel(ctx)
	defer cancel()
	type result struct {
		metric string
		value  any
		err    error
	}
	results := make(chan result, len(metrics))
	var wg sync.WaitGroup
	for _, metric := range metrics {
		one := q
		one.Metrics = nil
		value := metric
		one.Metric = &value
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, e := s.cached(batch, "fleet:series:"+one.cacheIdentity()+":"+stamp, func() (any, error) { return s.seriesBody(batch, one, names) })
			results <- result{metric, v, e}
		}()
	}
	out := map[string]any{}
	var firstError error
	for range metrics {
		r := <-results
		if r.err != nil && firstError == nil {
			firstError = r.err
			cancel()
		}
		if r.err == nil {
			out[r.metric] = r.value
		}
	}
	wg.Wait()
	if firstError != nil {
		return nil, firstError
	}
	return HealthDigest{"series": out}, nil
}
func (s *FleetService) Events(ctx context.Context, user identity.User, q FleetQuery) (HealthDigest, error) {
	return s.cachedBody(ctx, "events", user, q, func(q FleetQuery, names map[string]any) (HealthDigest, error) { return s.eventsBody(ctx, q, names) })
}
func (s *FleetService) eventsBody(ctx context.Context, q FleetQuery, names map[string]any) (HealthDigest, error) {
	label, window, f, e := parseFleetCommon(q, "24h")
	if e != nil {
		return nil, e
	}
	if q.Class != nil && *q.Class != "" && !IdentOK(*q.Class) {
		return nil, core.Error{Kind: core.Invalid, Detail: "bad class"}
	}
	sortKey := queryText(q.Sort, "")
	desc := queryText(q.Dir, "desc") != "asc"
	offset := queryUint(q.Offset, 0)
	pageSQL, totalSQL, e := FleetEventsSQL(f, window, q.Class, sortKey, desc, queryUint(q.Limit, 200), offset)
	if e != nil {
		return nil, e
	}
	if e = s.requireSink(); e != nil {
		return nil, e
	}
	var rows, total []any
	var rowsErr, totalErr error
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); rows, rowsErr = s.sink.QueryRows(ctx, pageSQL) }()
	go func() { defer wg.Done(); total, totalErr = s.sink.QueryRows(ctx, totalSQL) }()
	wg.Wait()
	if rowsErr != nil {
		return nil, rowsErr
	}
	out := make([]any, 0, len(rows))
	for _, r := range rows {
		row, _ := r.(map[string]any)
		if row == nil {
			row = map[string]any{}
		}
		if raw, ok := row["detail"].(string); ok {
			value, e := decodeValue([]byte(raw))
			if e != nil {
				value = nil
			}
			row["detail"] = value
		}
		row["cluster"] = fleetClusterJSON(names, fleetRowString(r, "cluster_id"))
		out = append(out, row)
	}
	if totalErr != nil {
		return nil, totalErr
	}
	var count uint64
	if len(total) > 0 {
		count = fleetU64(fleetRowNumber(total[0], "n"))
	}
	if sortKey == "" {
		sortKey = "ts"
	}
	dir := "asc"
	if desc {
		dir = "desc"
	}
	return HealthDigest{"window": label, "sort": sortKey, "dir": dir, "total": count, "offset": offset, "rows": out}, nil
}
func (s *FleetService) Requests(ctx context.Context, user identity.User, q FleetQuery) (HealthDigest, error) {
	q, e := s.scoped(ctx, user, q)
	if e != nil {
		return nil, e
	}
	label, window, f, e := parseFleetCommon(q, "24h")
	if e != nil {
		return nil, e
	}
	if e = s.requireSink(); e != nil {
		return nil, e
	}
	enabled, disabled := []any{}, []any{}
	repo := k8s.NewMonitorRepo(s.store)
	if clusters, e := k8s.NewClustersRepo(s.store).List(ctx); e == nil {
		for _, c := range clusters {
			if !fleetScopeHasCluster(q.Scope, c.ID) {
				continue
			}
			on := false
			if cfg, e := repo.GetConfig(ctx, c.ID); e == nil && cfg != nil {
				on = cfg.RequestLabels
			}
			v := map[string]any{"id": c.ID, "name": c.Name}
			if on {
				enabled = append(enabled, v)
			} else {
				disabled = append(disabled, v)
			}
		}
	}
	names := visibleFleetNames(s.clusterNames(ctx), q.Scope)
	raw, e := s.cached(ctx, "fleet:requests-rows:"+q.cacheIdentity()+":"+fleetRegistryStamp(names), func() (any, error) { return s.sink.QueryRows(ctx, FleetRequestsSQL(f, window)) })
	if e != nil {
		return nil, e
	}
	rows, _ := raw.([]any)
	out := []any{}
	for _, r := range rows {
		path := fleetRowString(r, "path")
		if path == "" {
			continue
		}
		rps, errRPS := fleetRowNumber(r, "rps"), fleetRowNumber(r, "err_rps")
		errPct := 0.0
		if rps > 0 {
			errPct = 100 * errRPS / rps
		}
		out = append(out, map[string]any{"path": path, "method": fleetRowString(r, "method"), "rps": rps, "err_pct": errPct, "avg_ms": fleetRowNumber(r, "avg_ms")})
	}
	return HealthDigest{"window": label, "enabled_on": enabled, "disabled_on": disabled, "rows": out}, nil
}
