package monitor

// Source: monitor/collector.rs serialization, status persistence, event watch
// reduction, transport cache and scheduling arithmetic. Runtime cycle wiring
// is separate so these helpers never infer a host profile or launch a CLI.
import (
	"context"
	"encoding/json"
	"fmt"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/k8s"
	"reflect"
	"strconv"
	"strings"
	"time"
)

var StatusMetrics = []string{"restarts_total", "ready", "phase_running", "mem_limit_bytes", "cpu_request_millis", "pod_age_seconds"}
var eventReasons = []string{"OOMKilling", "Killing", "Unhealthy", "BackOff", "Evicted", "Preempted", "ScalingReplicaSet", "SuccessfulCreate", "SuccessfulDelete", "FailedScheduling"}

const transportTTL = time.Hour
const statusHeartbeat = 15 * time.Minute
const maxBackoff = 15 * time.Minute
const purgeEvery = 24 * time.Hour
const eventsWatchSeconds = 1
const metricsCredentialsRejected = "forbidden: credentials rejected (metrics-server answered HTTP 401); restarting the proxy"

type CycleOutcome struct {
	Status                        k8s.MonitorStatusRow
	Snapshot                      *Snapshot
	SamplesWritten, EventsWritten int
	Unreachable                   bool
}

func timestampMillis(at chronotime.Time) string {
	base := strings.TrimSuffix(at.RFC3339(), "+00:00")
	if i := strings.IndexByte(base, '.'); i >= 0 {
		base = base[:i]
	}
	return fmt.Sprintf("%s.%03dZ", base, (at.Nanosecond()%1_000_000_000)/1_000_000)
}
func jsonInt(v int64) json.Number { return json.Number(strconv.FormatInt(v, 10)) }
func SamplesNDJSON(cluster string, at chronotime.Time, pod PodSnap, container string, samples []Sample, extra map[string]string) string {
	var out strings.Builder
	stamp := timestampMillis(at)
	for _, s := range samples {
		labels := map[string]any{}
		for k, v := range extra {
			labels[k] = v
		}
		for k, v := range s.Labels {
			labels[k] = v
		}
		out.WriteString(valueText(map[string]any{"ts": stamp, "cluster_id": cluster, "namespace": pod.Namespace, "workload_kind": pod.WorkloadKind, "workload": pod.Workload, "pod": pod.Name, "container": container, "metric": s.Metric, "labels": labels, "value": s.Value}))
		out.WriteByte('\n')
	}
	return out.String()
}
func EventsNDJSON(cluster string, at chronotime.Time, rows []Classified, events []EventHint, snapshot Snapshot) string {
	var out strings.Builder
	for _, r := range rows {
		actor, _ := strings.CutPrefix(r.PlannedBy, "otto:")
		if !strings.HasPrefix(r.PlannedBy, "otto:") {
			actor = ""
		}
		detail := valueText(map[string]any{"planned_by": r.PlannedBy, "workload_kind": r.WorkloadKind, "prev_restarts": jsonInt(r.PrevRestarts), "next_restarts": jsonInt(r.NextRestarts)})
		out.WriteString(valueText(map[string]any{"ts": r.At, "cluster_id": cluster, "namespace": r.Namespace, "workload": r.Workload, "pod": r.Pod, "container": r.Container, "kind": r.Kind, "class": string(r.Class), "reason": r.Reason, "exit_code": jsonInt(int64(r.ExitCode)), "detail": detail, "actor": actor}))
		out.WriteByte('\n')
	}
	for _, e := range events {
		workload, pod := e.InvolvedName, ""
		if e.InvolvedKind == "Pod" {
			workload = ""
			pod = e.InvolvedName
			if p, ok := snapshot[SnapKey(e.Namespace, e.InvolvedName)]; ok {
				workload = p.Workload
			}
		}
		detail := valueText(map[string]any{"message": e.Message, "involved_kind": e.InvolvedKind, "involved_name": e.InvolvedName})
		out.WriteString(valueText(map[string]any{"ts": timestampMillis(e.At), "cluster_id": cluster, "namespace": e.Namespace, "workload": workload, "pod": pod, "container": "", "kind": "k8s_event", "class": "", "reason": e.Reason, "exit_code": jsonInt(0), "detail": detail, "actor": ""}))
		out.WriteByte('\n')
	}
	return out.String()
}
func StatusSamples(p PodSnap, now chronotime.Time) []Sample {
	var restarts, age int64
	for _, c := range p.Containers {
		restarts += c.Restarts
	}
	if created, e := chronotime.ParseRFC3339(p.Created); e == nil {
		age = max(now.Sub(created).NumSeconds(), 0)
	}
	ready, running := 0.0, 0.0
	if p.Ready {
		ready = 1
	}
	if p.Phase == "Running" {
		running = 1
	}
	values := []float64{float64(restarts), ready, running, float64(p.MemLimit), float64(p.CPURequest), float64(age)}
	out := make([]Sample, 0, 6)
	for i, m := range StatusMetrics {
		out = append(out, Sample{Metric: m, Labels: map[string]string{}, Value: values[i]})
	}
	return out
}
func MetricsServerSamples(containers [][2]int64) []Sample {
	var cpu, mem int64
	for _, c := range containers {
		cpu += c[0]
		mem += c[1]
	}
	return []Sample{{Metric: "cpu_millis", Labels: map[string]string{}, Value: float64(cpu)}, {Metric: "mem_working_set_bytes", Labels: map[string]string{}, Value: float64(mem)}}
}
func firstEventString(v any, paths ...string) *string {
	for _, path := range paths {
		if s := k8s.JSONStringAt(v, path); s != nil {
			return s
		}
	}
	return nil
}
func ParseEventHints(list any, since *chronotime.Time) []EventHint {
	out := []EventHint{}
	for _, event := range k8s.JSONArrayAt(list, "/items") {
		reason := k8s.JSONStringAt(event, "/reason")
		if reason == nil || !contains(eventReasons, *reason) {
			continue
		}
		stamp := firstEventString(event, "/lastTimestamp", "/eventTime", "/firstTimestamp")
		if stamp == nil {
			continue
		}
		at, e := chronotime.ParseRFC3339(*stamp)
		if e != nil || since != nil && at.Before(*since) {
			continue
		}
		s := func(path string) string {
			v := k8s.JSONStringAt(event, path)
			if v == nil {
				return ""
			}
			return *v
		}
		ns := ""
		if v := firstEventString(event, "/metadata/namespace", "/involvedObject/namespace"); v != nil {
			ns = *v
		}
		out = append(out, EventHint{Namespace: ns, Reason: *reason, Message: s("/message"), At: at, InvolvedKind: s("/involvedObject/kind"), InvolvedName: s("/involvedObject/name")})
	}
	return out
}

type NamespaceEvents struct {
	Hints           []EventHint
	ResourceVersion *string
}

func ParseEventWatch(body string, since *chronotime.Time) (NamespaceEvents, bool) {
	items := []any{}
	var rv *string
	for _, line := range strings.Split(body, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		ev, e := decodeValue([]byte(line))
		if e != nil {
			continue
		}
		kind, _ := rowString(ev, "type")
		switch kind {
		case "ERROR":
			return NamespaceEvents{}, false
		case "ADDED", "MODIFIED":
			obj, ok := k8s.JSONValueAt(ev, "/object")
			if ok {
				if v := k8s.JSONStringAt(obj, "/metadata/resourceVersion"); v != nil {
					rv = v
				}
				items = append(items, obj)
			}
		}
	}
	return NamespaceEvents{ParseEventHints(map[string]any{"items": items}, since), rv}, true
}
func StatusChanged(p PodSnap, old *PodSnap) bool {
	if old == nil {
		return true
	}
	restarts := func(p PodSnap) int64 {
		var total int64
		for _, c := range p.Containers {
			total += c.Restarts
		}
		return total
	}
	return restarts(p) != restarts(*old) || p.Ready != old.Ready || (p.Phase == "Running") != (old.Phase == "Running") || p.MemLimit != old.MemLimit || p.CPURequest != old.CPURequest
}

type transportDecision struct {
	used TransportUsed
	want Transport
	at   time.Time
}

func cachedTransport(c *transportDecision, want Transport, now time.Time) *TransportUsed {
	if c == nil || c.want != want || now.Sub(c.at) >= transportTTL {
		return nil
	}
	v := c.used
	return &v
}
func rememberTransport(c **transportDecision, want Transport, used TransportUsed, now time.Time) {
	*c = &transportDecision{used, want, now}
}
func FailureBackoff(interval time.Duration, failures uint32) time.Duration {
	if interval >= maxBackoff {
		return interval
	}
	return max(interval, min(maxBackoff, interval*time.Duration(uint32(1)<<min(failures, 10))))
}
func NeedsPurge(retention, tableTTL uint32) bool { return min(90, max(1, retention)) < tableTTL }
func metricsDenial(status uint16) error {
	switch status {
	case 401:
		return core.Error{Kind: core.Unauthorized}
	case 403:
		return core.Error{Kind: core.Forbidden, Detail: "cluster RBAC: metrics-server answered HTTP 403"}
	default:
		return nil
	}
}
func metricsServerState(state string, forbidden *string, rejected bool) string {
	if state == "ok" {
		return state
	}
	if forbidden != nil {
		return "forbidden: " + *forbidden
	}
	if rejected {
		return metricsCredentialsRejected
	}
	return state
}

func normalizedSnapshotPod(p PodSnap) PodSnap {
	if p.Containers == nil {
		p.Containers = map[string]ContainerSnap{}
	}
	if p.Labels == nil {
		p.Labels = map[string]string{}
	}
	if p.Images == nil {
		p.Images = []string{}
	}
	return p
}
func equalSnapshot(a, b Snapshot) bool {
	if len(a) != len(b) {
		return false
	}
	for k, p := range a {
		other, ok := b[k]
		if !ok || !reflect.DeepEqual(normalizedSnapshotPod(p), normalizedSnapshotPod(other)) {
			return false
		}
	}
	return true
}
func storeStatus(ctx context.Context, repo *k8s.MonitorRepo, status k8s.MonitorStatusRow, cur, baseline *Snapshot) (bool, error) {
	if cur == nil || cur == baseline || baseline != nil && equalSnapshot(*cur, *baseline) {
		return false, repo.UpsertStatusKeepSnapshot(ctx, status)
	}
	raw, e := json.Marshal(*cur)
	if e != nil {
		raw = []byte("{}")
	}
	if e = repo.UpsertStatusWithSnapshotString(ctx, status, string(raw)); e != nil {
		return false, e
	}
	return true, nil
}
func cloneSnapshot(snapshot Snapshot) Snapshot {
	out := Snapshot{}
	for k, p := range snapshot {
		p = normalizedSnapshotPod(p)
		p.Images = append([]string{}, p.Images...)
		labels := map[string]string{}
		for k, v := range p.Labels {
			labels[k] = v
		}
		p.Labels = labels
		containers := map[string]ContainerSnap{}
		for k, c := range p.Containers {
			if c.LastFinished != nil {
				v := *c.LastFinished
				c.LastFinished = &v
			}
			containers[k] = c
		}
		p.Containers = containers
		if p.FirstPort != nil {
			v := *p.FirstPort
			p.FirstPort = &v
		}
		out[k] = p
	}
	return out
}

// PersistOutcome clones the one-off snapshot before publishing, matching
// source out.snapshot.clone().map(Arc::new); the cache's borrow is immutable.
func PersistOutcome(ctx context.Context, repo *k8s.MonitorRepo, latest *LatestSnapshots, out CycleOutcome) error {
	var current *Snapshot
	if out.Snapshot != nil {
		v := cloneSnapshot(*out.Snapshot)
		current = &v
	}
	if _, e := storeStatus(ctx, repo, out.Status, current, nil); e != nil {
		return e
	}
	if current != nil {
		latest.Publish(out.Status.ClusterID, out.Status.LastCycleAt, current)
	}
	return nil
}
