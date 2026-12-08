package monitor

import (
	"otto/internal/chronotime"
	"otto/internal/k8s"
	"sort"
	"strings"
	"time"
)

type ContainerSnap struct {
	Restarts      int64   `json:"restarts"`
	LastReason    string  `json:"last_reason"`
	LastExit      int32   `json:"last_exit"`
	LastFinished  *string `json:"last_finished"`
	WaitingReason string  `json:"waiting_reason"`
}
type PodSnap struct {
	Namespace    string                   `json:"namespace"`
	Name         string                   `json:"name"`
	Phase        string                   `json:"phase"`
	Ready        bool                     `json:"ready"`
	OwnerKind    string                   `json:"owner_kind"`
	Owner        string                   `json:"owner"`
	WorkloadKind string                   `json:"workload_kind"`
	Workload     string                   `json:"workload"`
	Node         string                   `json:"node"`
	Containers   map[string]ContainerSnap `json:"containers"`
	MemLimit     int64                    `json:"mem_limit"`
	CPURequest   int64                    `json:"cpu_request"`
	Images       []string                 `json:"images"`
	Labels       map[string]string        `json:"labels"`
	Created      string                   `json:"created"`
	Deleting     bool                     `json:"deleting"`
	FirstPort    *uint16                  `json:"first_port"`
	PodReason    string                   `json:"pod_reason"`
	Version      string                   `json:"version"`
}

func DefaultPodSnap() PodSnap {
	return PodSnap{Containers: map[string]ContainerSnap{}, Images: []string{}, Labels: map[string]string{}}
}

type Snapshot map[string]PodSnap

func SnapKey(ns, name string) string { return ns + "/" + name }
func StripRSHash(rs string) string {
	at := strings.LastIndexByte(rs, '-')
	if at < 0 {
		return rs
	}
	suffix := rs[at+1:]
	if len(suffix) < 5 {
		return rs
	}
	for _, b := range []byte(suffix) {
		if !(b >= 'a' && b <= 'z' || b >= '0' && b <= '9') {
			return rs
		}
	}
	return rs[:at]
}
func WorkloadOf(ownerKind, owner, podName string, labels map[string]string) (string, string) {
	switch ownerKind {
	case "ReplicaSet":
		kind := "deployment"
		if _, exists := labels["rollouts-pod-template-hash"]; exists {
			kind = "rollout"
		}
		return kind, StripRSHash(owner)
	case "StatefulSet":
		return "statefulset", owner
	case "DaemonSet":
		return "daemonset", owner
	case "Job":
		at := strings.LastIndexByte(owner, '-')
		if at >= 0 {
			suffix := owner[at+1:]
			valid := len(suffix) >= 8
			for _, b := range []byte(suffix) {
				if b < '0' || b > '9' {
					valid = false
				}
			}
			if valid {
				return "cronjob", owner[:at]
			}
		}
		return "job", owner
	case "":
		return "pod", podName
	default:
		return asciiLower(ownerKind), owner
	}
}
func stringAt(value any, path, defaultValue string) string {
	if p := k8s.JSONStringAt(value, path); p != nil {
		return *p
	}
	return defaultValue
}
func integerAt(value any, path string) int64 {
	if p := k8s.JSONIntAt(value, path); p != nil {
		return *p
	}
	return 0
}
func containerSnap(status any) ContainerSnap {
	return ContainerSnap{Restarts: integerAt(status, "/restartCount"), LastReason: stringAt(status, "/lastState/terminated/reason", ""), LastExit: int32(integerAt(status, "/lastState/terminated/exitCode")), LastFinished: k8s.JSONStringAt(status, "/lastState/terminated/finishedAt"), WaitingReason: stringAt(status, "/state/waiting/reason", "")}
}
func SnapshotPod(item any) PodSnap {
	p := DefaultPodSnap()
	labels, _ := k8s.JSONValueAt(item, "/metadata/labels")
	p.Labels = k8s.JSONStringMap(labels)
	owners := k8s.JSONArrayAt(item, "/metadata/ownerReferences")
	var owner any
	for _, candidate := range owners {
		if b := k8s.JSONBoolAt(candidate, "/controller"); b != nil && *b {
			owner = candidate
			break
		}
	}
	if owner == nil && len(owners) > 0 {
		owner = owners[0]
	}
	p.OwnerKind = stringAt(owner, "/kind", "")
	p.Owner = stringAt(owner, "/name", "")
	p.Namespace = stringAt(item, "/metadata/namespace", "")
	p.Name = stringAt(item, "/metadata/name", "")
	p.WorkloadKind, p.Workload = WorkloadOf(p.OwnerKind, p.Owner, p.Name, p.Labels)
	for _, status := range k8s.JSONArrayAt(item, "/status/containerStatuses") {
		p.Containers[stringAt(status, "/name", "")] = containerSnap(status)
	}
	specs := k8s.JSONArrayAt(item, "/spec/containers")
	for _, spec := range specs {
		if raw := k8s.JSONStringAt(spec, "/resources/limits/memory"); raw != nil {
			if n := k8s.ParseMemBytes(*raw); n != nil {
				p.MemLimit += *n
			}
		}
		if raw := k8s.JSONStringAt(spec, "/resources/requests/cpu"); raw != nil {
			if n := k8s.ParseCPUMillicores(*raw); n != nil {
				p.CPURequest += *n
			}
		}
		if image := k8s.JSONStringAt(spec, "/image"); image != nil {
			p.Images = append(p.Images, *image)
		}
	}
	foundPort := false
	for _, spec := range specs {
		for _, port := range k8s.JSONArrayAt(spec, "/ports") {
			if n := k8s.JSONIntAt(port, "/containerPort"); n != nil {
				if *n >= 0 && *n <= 65535 {
					port := uint16(*n)
					p.FirstPort = &port
				}
				foundPort = true
				break
			}
		}
		if foundPort {
			break
		}
	}
	for _, condition := range k8s.JSONArrayAt(item, "/status/conditions") {
		if stringAt(condition, "/type", "") == "Ready" && stringAt(condition, "/status", "") == "True" {
			p.Ready = true
			break
		}
	}
	p.Phase = stringAt(item, "/status/phase", "Unknown")
	p.Node = stringAt(item, "/spec/nodeName", "")
	p.Created = stringAt(item, "/metadata/creationTimestamp", "")
	_, p.Deleting = k8s.JSONValueAt(item, "/metadata/deletionTimestamp")
	p.PodReason = stringAt(item, "/status/reason", "")
	return p
}
func SnapshotFromPodList(list any) Snapshot {
	out := Snapshot{}
	for _, item := range k8s.JSONArrayAt(list, "/items") {
		p := SnapshotPod(item)
		out[SnapKey(p.Namespace, p.Name)] = p
	}
	return out
}

type Class string

const (
	Oom       Class = "oom"
	Crash     Class = "crash"
	ProbeKill Class = "probe"
	Planned   Class = "planned"
	Completed Class = "completed"
	Unknown   Class = "unknown"
)

type Classified struct {
	Kind         string `json:"kind"`
	Class        Class  `json:"class"`
	Namespace    string `json:"namespace"`
	WorkloadKind string `json:"workload_kind"`
	Workload     string `json:"workload"`
	Pod          string `json:"pod"`
	Container    string `json:"container"`
	Reason       string `json:"reason"`
	ExitCode     int32  `json:"exit_code"`
	PlannedBy    string `json:"planned_by"`
	PrevRestarts int64  `json:"prev_restarts"`
	NextRestarts int64  `json:"next_restarts"`
	At           string `json:"at"`
}
type EventHint struct {
	Namespace, Reason, Message string
	At                         chronotime.Time
	InvolvedKind, InvolvedName string
}
type ActionHint struct {
	Namespace, Workload string
	At                  chronotime.Time
	Actor               string
}

func addTime(at chronotime.Time, d time.Duration) chronotime.Time {
	result, err := at.CheckedAdd(chronotime.DeltaFromDuration(d))
	if err != nil {
		panic(err)
	}
	return result
}
func eventMatches(e EventHint, ns, name string, at chronotime.Time, window time.Duration) bool {
	return e.Namespace == ns && e.InvolvedKind == "Pod" && e.InvolvedName == name && !e.At.After(addTime(at, time.Minute)) && !e.At.Before(addTime(at, -window))
}
func classifyRestart(c ContainerSnap, events []EventHint, ns, pod string, now chronotime.Time) Class {
	if c.LastReason == "OOMKilled" {
		return Oom
	}
	for _, e := range events {
		if e.Reason == "OOMKilling" && eventMatches(e, ns, pod, now, 10*time.Minute) {
			return Oom
		}
	}
	at := now
	if c.LastFinished != nil {
		if parsed, e := chronotime.ParseRFC3339(*c.LastFinished); e == nil {
			at = parsed
		}
	}
	unhealthy, killing := false, false
	for _, e := range events {
		if !eventMatches(e, ns, pod, at, 2*time.Minute) {
			continue
		}
		if e.Reason == "Unhealthy" && strings.Contains(e.Message, "Liveness") {
			unhealthy = true
		}
		if e.Reason == "Killing" {
			killing = true
		}
	}
	if unhealthy && killing {
		return ProbeKill
	}
	if c.LastReason == "Error" || c.LastReason == "ContainerCannotRun" || c.LastReason == "StartError" || c.LastExit != 0 || c.WaitingReason == "CrashLoopBackOff" {
		return Crash
	}
	return Unknown
}
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

type workloadGroup struct{ namespace, workload string }

func sortedGroups(groups map[workloadGroup]struct{}) []workloadGroup {
	out := make([]workloadGroup, 0, len(groups))
	for group := range groups {
		out = append(out, group)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].namespace != out[j].namespace {
			return out[i].namespace < out[j].namespace
		}
		return out[i].workload < out[j].workload
	})
	return out
}
func churn(p PodSnap, class Class, by, at string) Classified {
	return Classified{Kind: "churn", Class: class, Namespace: p.Namespace, WorkloadKind: p.WorkloadKind, Workload: p.Workload, Pod: p.Name, Reason: p.PodReason, PlannedBy: by, At: at}
}
func Classify(prev, cur Snapshot, events []EventHint, actions []ActionHint, now chronotime.Time) []Classified {
	out := []Classified{}
	if len(prev) == 0 {
		return out
	}
	nowString := now.RFC3339()
	for _, key := range sortedKeys(cur) {
		p := cur[key]
		old, exists := prev[key]
		if !exists {
			continue
		}
		for _, name := range sortedKeys(p.Containers) {
			c := p.Containers[name]
			before := old.Containers[name].Restarts
			if c.Restarts <= before {
				continue
			}
			at := nowString
			if c.LastFinished != nil {
				at = *c.LastFinished
			}
			out = append(out, Classified{Kind: "restart", Class: classifyRestart(c, events, p.Namespace, p.Name, now), Namespace: p.Namespace, WorkloadKind: p.WorkloadKind, Workload: p.Workload, Pod: p.Name, Container: name, Reason: c.LastReason, ExitCode: c.LastExit, PrevRestarts: before, NextRestarts: c.Restarts, At: at})
		}
	}
	gone, newPods := []PodSnap{}, []PodSnap{}
	groups := map[workloadGroup]struct{}{}
	for _, key := range sortedKeys(prev) {
		if _, exists := cur[key]; !exists {
			p := prev[key]
			gone = append(gone, p)
			groups[workloadGroup{p.Namespace, p.Workload}] = struct{}{}
		}
	}
	for _, key := range sortedKeys(cur) {
		if _, exists := prev[key]; !exists {
			p := cur[key]
			newPods = append(newPods, p)
			groups[workloadGroup{p.Namespace, p.Workload}] = struct{}{}
		}
	}
	for _, group := range sortedGroups(groups) {
		g, n := []PodSnap{}, []PodSnap{}
		for _, p := range gone {
			if p.Namespace == group.namespace && p.Workload == group.workload {
				g = append(g, p)
			}
		}
		for _, p := range newPods {
			if p.Namespace == group.namespace && p.Workload == group.workload {
				n = append(n, p)
			}
		}
		sample := PodSnap{}
		if len(g) > 0 {
			sample = g[0]
		} else if len(n) > 0 {
			sample = n[0]
		} else {
			continue
		}
		finished := true
		for _, p := range g {
			if p.Phase != "Succeeded" && p.Phase != "Running" {
				finished = false
			}
		}
		if (sample.WorkloadKind == "job" || sample.WorkloadKind == "cronjob") && finished && len(n) == 0 {
			for _, p := range g {
				out = append(out, churn(p, Completed, "", nowString))
			}
			continue
		}
		owners := map[string]bool{}
		for _, p := range g {
			owners[p.Owner] = true
		}
		disjoint := true
		for _, p := range n {
			if owners[p.Owner] {
				disjoint = false
				break
			}
		}
		rollout := len(g) > 0 && len(n) > 0 && disjoint
		var action *ActionHint
		for i := range actions {
			a := &actions[i]
			delta := now.Sub(a.At)
			recent := delta.NumSeconds() < 300 || delta.NumSeconds() == 300 && delta.SubsecNanos() <= 0
			if a.Namespace == group.namespace && a.Workload == group.workload && recent && (action == nil || !a.At.Before(action.At)) {
				action = a
			}
		}
		scaled := false
		for _, e := range events {
			if e.Namespace == group.namespace && e.Reason == "ScalingReplicaSet" && !e.At.Before(addTime(now, -10*time.Minute)) && (e.InvolvedName == group.workload || strings.Contains(e.Message, " "+group.workload+"-") || strings.Contains(e.Message, " "+group.workload+" ")) {
				scaled = true
				break
			}
		}
		all := append(append([]PodSnap{}, g...), n...)
		for i, p := range all {
			drained := p.PodReason == "Evicted" || p.PodReason == "Preempted"
			if !drained {
				for _, e := range events {
					if (e.Reason == "Evicted" || e.Reason == "Preempted") && eventMatches(e, p.Namespace, p.Name, now, 10*time.Minute) {
						drained = true
						break
					}
				}
			}
			class, by := Unknown, ""
			switch {
			case action != nil:
				class, by = Planned, "otto:"+action.Actor
			case rollout:
				class, by = Planned, "rollout"
			case drained:
				class, by = Planned, "drain"
			case scaled:
				class, by = Planned, "scale"
			case p.Deleting && i < len(g):
				class, by = Planned, "scale"
			}
			out = append(out, churn(p, class, by, nowString))
		}
	}
	return out
}
func dominantVersion(pods []PodSnap) string {
	counts := map[string]int{}
	for _, p := range pods {
		if p.Version != "" {
			counts[p.Version]++
		}
	}
	best, count := "", 0
	for _, version := range sortedKeys(counts) {
		if counts[version] > count {
			best, count = version, counts[version]
		}
	}
	return best
}
func VersionChanges(prev, cur Snapshot, now chronotime.Time) []Classified {
	groups := map[workloadGroup]struct{}{}
	for _, p := range cur {
		groups[workloadGroup{p.Namespace, p.Workload}] = struct{}{}
	}
	out := []Classified{}
	for _, group := range sortedGroups(groups) {
		beforePods, afterPods := []PodSnap{}, []PodSnap{}
		for _, key := range sortedKeys(prev) {
			p := prev[key]
			if p.Namespace == group.namespace && p.Workload == group.workload {
				beforePods = append(beforePods, p)
			}
		}
		for _, key := range sortedKeys(cur) {
			p := cur[key]
			if p.Namespace == group.namespace && p.Workload == group.workload {
				afterPods = append(afterPods, p)
			}
		}
		before, after := dominantVersion(beforePods), dominantVersion(afterPods)
		if before == "" || after == "" || before == after {
			continue
		}
		count := int64(0)
		for _, p := range afterPods {
			if p.Version == after {
				count++
			}
		}
		out = append(out, Classified{Kind: "version", Class: Planned, Namespace: group.namespace, WorkloadKind: afterPods[0].WorkloadKind, Workload: group.workload, Reason: before + " → " + after, PlannedBy: "rollout", NextRestarts: count, At: now.RFC3339()})
	}
	return out
}
