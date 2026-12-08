package monitor

import (
	"encoding/json"
	"otto/internal/chronotime"
	"reflect"
	"testing"
	"time"
)

func classifyNow(t *testing.T) chronotime.Time {
	t.Helper()
	v, e := chronotime.ParseRFC3339("2030-01-02T12:00:00Z")
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func shifted(t *testing.T, now chronotime.Time, d time.Duration) chronotime.Time {
	t.Helper()
	v, e := now.CheckedAdd(chronotime.DeltaFromDuration(d))
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func snap(name, owner string, restarts int64, reason string, exit int32) PodSnap {
	p := DefaultPodSnap()
	p.Namespace = "ns"
	p.Name = name
	p.Phase = "Running"
	p.Ready = true
	p.OwnerKind = "ReplicaSet"
	p.Owner = owner
	p.WorkloadKind = "deployment"
	p.Workload = StripRSHash(owner)
	p.Containers = map[string]ContainerSnap{"main": {Restarts: restarts, LastReason: reason, LastExit: exit}}
	return p
}
func snaps(pods ...PodSnap) Snapshot {
	s := Snapshot{}
	for _, p := range pods {
		s[SnapKey(p.Namespace, p.Name)] = p
	}
	return s
}
func event(name, reason, message string, at chronotime.Time) EventHint {
	return EventHint{Namespace: "ns", Reason: reason, Message: message, At: at, InvolvedKind: "Pod", InvolvedName: name}
}
func TestSourceRestartClassificationBaselineAndReset(t *testing.T) {
	now := classifyNow(t)
	for _, tc := range []struct {
		reason  string
		exit    int32
		waiting string
		class   Class
	}{{"OOMKilled", 137, "", Oom}, {"Error", 2, "", Crash}, {"ContainerCannotRun", 0, "", Crash}, {"StartError", 0, "", Crash}, {"", 1, "", Crash}, {"", 0, "CrashLoopBackOff", Crash}, {"", 0, "", Unknown}} {
		p := snap("frb-a", "frb-769767cc74", 1, tc.reason, tc.exit)
		c := p.Containers["main"]
		c.WaitingReason = tc.waiting
		p.Containers["main"] = c
		out := Classify(snaps(snap("frb-a", "frb-769767cc74", 0, "", 0)), snaps(p), nil, nil, now)
		if len(out) != 1 || out[0].Class != tc.class || out[0].Kind != "restart" || out[0].ExitCode != tc.exit || out[0].Workload != "frb" || out[0].PrevRestarts != 0 || out[0].NextRestarts != 1 || out[0].At != now.RFC3339() {
			t.Fatal(tc, out)
		}
	}
	if out := Classify(nil, snaps(snap("a", "a-1111111111", 3, "Error", 1)), nil, nil, now); len(out) != 0 {
		t.Fatal("first cycle", out)
	}
	if out := Classify(snaps(snap("r-a", "r-1111111111", 5, "Error", 1)), snaps(snap("r-a", "r-1111111111", 0, "", 0)), nil, nil, now); len(out) != 0 {
		t.Fatal("counter reset", out)
	}
	prev := snap("p-a", "p-1234567890", 0, "", 0)
	cur := snap("p-a", "p-1234567890", 1, "Error", 137)
	hints := []EventHint{event("p-a", "Unhealthy", "Liveness probe failed: HTTP 503", shifted(t, now, -50*time.Second)), event("p-a", "Killing", "restarted", shifted(t, now, -40*time.Second))}
	if out := Classify(snaps(prev), snaps(cur), hints, nil, now); len(out) != 1 || out[0].Class != ProbeKill {
		t.Fatal(out)
	}
	// OOM has higher precedence than liveness and crash, bounded by source's
	// inclusive [-10m,+1m] event window and exact Pod identity.
	hints = append(hints, event("p-a", "OOMKilling", "", shifted(t, now, time.Minute)))
	if out := Classify(snaps(prev), snaps(cur), hints, nil, now); out[0].Class != Oom {
		t.Fatal(out)
	}
	hints[len(hints)-1].At = shifted(t, now, time.Minute+time.Nanosecond)
	if out := Classify(snaps(prev), snaps(cur), hints, nil, now); out[0].Class != ProbeKill {
		t.Fatal(out)
	}
	c := cur.Containers["main"]
	c.LastFinished = ptr("invalid-but-retained")
	cur.Containers["main"] = c
	if out := Classify(snaps(prev), snaps(cur), nil, nil, now); out[0].At != "invalid-but-retained" {
		t.Fatal(out)
	}
}
func TestSourceChurnPlanningCompletionAndOrdering(t *testing.T) {
	now := classifyNow(t)
	old := snap("adm-old", "admission-1111111111", 0, "", 0)
	new := snap("adm-new", "admission-2222222222", 0, "", 0)
	out := Classify(snaps(old), snaps(new), nil, nil, now)
	if len(out) != 2 || out[0].Pod != "adm-old" || out[1].Pod != "adm-new" {
		t.Fatal(out)
	}
	for _, c := range out {
		if c.Kind != "churn" || c.Class != Planned || c.PlannedBy != "rollout" {
			t.Fatal(c)
		}
	}
	new.Owner = old.Owner
	actions := []ActionHint{{Namespace: "ns", Workload: "admission", At: shifted(t, now, -time.Minute), Actor: "person"}, {Namespace: "ns", Workload: "admission", At: shifted(t, now, 24*time.Hour), Actor: "future"}}
	out = Classify(snaps(old), snaps(new), nil, actions, now)
	for _, c := range out {
		if c.Class != Planned || c.PlannedBy != "otto:future" {
			t.Fatal("source action filter has no future upper bound", c)
		}
	}
	old.PodReason = "Evicted"
	out = Classify(snaps(old), nil, nil, nil, now)
	if len(out) != 1 || out[0].PlannedBy != "drain" || out[0].Reason != "Evicted" {
		t.Fatal(out)
	}
	old.PodReason = ""
	old.Deleting = true
	out = Classify(snaps(old), nil, nil, nil, now)
	if out[0].PlannedBy != "scale" {
		t.Fatal(out)
	}
	old.Deleting = false
	hint := EventHint{Namespace: "ns", Reason: "ScalingReplicaSet", Message: "Scaled down replica set admission-1111111111 to 1", At: shifted(t, now, -30*time.Second), InvolvedKind: "Deployment", InvolvedName: "admission"}
	out = Classify(snaps(old), nil, []EventHint{hint}, nil, now)
	if out[0].PlannedBy != "scale" {
		t.Fatal(out)
	}
	old.WorkloadKind = "cronjob"
	old.Workload = "cleanup"
	old.Phase = "Succeeded"
	out = Classify(snaps(old), nil, nil, nil, now)
	if len(out) != 1 || out[0].Class != Completed || out[0].Kind != "churn" {
		t.Fatal(out)
	}
	old.Phase = "Running"
	out = Classify(snaps(old), nil, nil, nil, now)
	if out[0].Class != Completed {
		t.Fatal("source running Job removal is completion", out)
	}
}
func TestSourceVersionDominanceAndWorkloadDerivation(t *testing.T) {
	now := classifyNow(t)
	mk := func(name, version string) PodSnap {
		p := snap(name, "gm-1111111111", 0, "", 0)
		p.Version = version
		return p
	}
	prev := snaps(mk("gm-a", "5.02.27-201"), mk("gm-b", "5.02.27-201"), mk("gm-c", ""))
	cur := snaps(mk("gm-a", "5.02.28-205"), mk("gm-b", "5.02.28-205"), mk("gm-c", "5.02.27-201"))
	out := VersionChanges(prev, cur, now)
	if len(out) != 1 || out[0].Kind != "version" || out[0].Reason != "5.02.27-201 → 5.02.28-205" || out[0].NextRestarts != 2 || out[0].Workload != "gm" {
		t.Fatal(out)
	}
	if len(VersionChanges(cur, cur, now)) != 0 || len(VersionChanges(snaps(mk("gm-a", "")), cur, now)) != 0 {
		t.Fatal("unknown/unchanged")
	}
	// Equal-frequency versions choose the lexicographically smallest source key.
	out = VersionChanges(snaps(mk("gm-a", "old")), snaps(mk("gm-a", "b"), mk("gm-b", "a")), now)
	if out[0].Reason != "old → a" {
		t.Fatal(out)
	}
	for _, tc := range []struct{ kind, owner, name, wantKind, wantName string }{{"ReplicaSet", "auditlog-7c8dc556fb", "x", "deployment", "auditlog"}, {"Job", "cleanup-29312345", "x", "cronjob", "cleanup"}, {"Job", "one-off", "x", "job", "one-off"}, {"StatefulSet", "redis", "x", "statefulset", "redis"}, {"", "", "lonely", "pod", "lonely"}, {"DaemonSet", "agent", "x", "daemonset", "agent"}, {"ÉCUSTOM", "name", "x", "Écustom", "name"}} {
		k, n := WorkloadOf(tc.kind, tc.owner, tc.name, nil)
		if k != tc.wantKind || n != tc.wantName {
			t.Fatal(tc, k, n)
		}
	}
	if k, _ := WorkloadOf("ReplicaSet", "api-5d8f9c7b6", "x", map[string]string{"rollouts-pod-template-hash": "abc"}); k != "rollout" {
		t.Fatal(k)
	}
}
func TestSourceSnapshotFromPodAndNullDeletion(t *testing.T) {
	raw := `{"items":[{"metadata":{"name":"frb-769767cc74-s4ckn","namespace":"mscasino","creationTimestamp":"2026-09-01T00:00:00Z","labels":{"app":"frb","wrong":2},"ownerReferences":[{"kind":"Job","name":"not-controller"},{"kind":"ReplicaSet","name":"frb-769767cc74","controller":true}],"deletionTimestamp":null},"spec":{"nodeName":"n1","containers":[{"name":"frb","image":"reg/frb:5.02","ports":[{"containerPort":9000}],"resources":{"limits":{"memory":"512Mi"},"requests":{"cpu":"100m"}}}]},"status":{"phase":"Running","conditions":[{"type":"Ready","status":"True"}],"containerStatuses":[{"name":"frb","restartCount":1,"state":{"running":{}},"lastState":{"terminated":{"reason":"OOMKilled","exitCode":137,"finishedAt":"2026-09-04T10:00:00Z"}}}]}}]}`
	value, e := decodeValue([]byte(raw))
	if e != nil {
		t.Fatal(e)
	}
	s := SnapshotFromPodList(value)
	p := s["mscasino/frb-769767cc74-s4ckn"]
	if p.Workload != "frb" || p.WorkloadKind != "deployment" || p.MemLimit != 512*1024*1024 || p.CPURequest != 100 || p.FirstPort == nil || *p.FirstPort != 9000 || !p.Ready || !p.Deleting || len(p.Labels) != 1 || !reflect.DeepEqual(p.Images, []string{"reg/frb:5.02"}) {
		t.Fatal(p)
	}
	c := p.Containers["frb"]
	if c.Restarts != 1 || c.LastReason != "OOMKilled" || c.LastExit != 137 || c.LastFinished == nil {
		t.Fatal(c)
	}
	v, e := decodeValue([]byte(`{"spec":{"containers":[{"ports":[{"containerPort":65536},{"containerPort":9000}]}]}}`))
	if e != nil {
		t.Fatal(e)
	}
	if p := SnapshotPod(v); p.FirstPort != nil || p.Phase != "Unknown" {
		t.Fatal("source converts only the first numeric port", p)
	}
	b, e := json.Marshal(DefaultPodSnap())
	if e != nil {
		t.Fatal(e)
	}
	var obj map[string]any
	if e = json.Unmarshal(b, &obj); e != nil {
		t.Fatal(e)
	}
	if _, exists := obj["first_port"]; !exists || obj["first_port"] != nil || obj["containers"] == nil || obj["images"] == nil || obj["labels"] == nil {
		t.Fatal(string(b))
	}
}
