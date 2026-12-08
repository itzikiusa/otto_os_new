package k8s

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"otto/internal/chronotime"
)

func resourceNow() chronotime.Time { v, _ := chronotime.ParseRFC3339("2026-09-01T12:00:00Z"); return v }
func fixtureJSON(t *testing.T, name string) any {
	t.Helper()
	data, e := os.ReadFile(filepath.Join("testdata/testdata", name+".json"))
	if e != nil {
		t.Fatal(e)
	}
	v, e := ParseJSON(string(data))
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func rowsFrom(t *testing.T, kind Kind, name string) []Row {
	t.Helper()
	out := []Row{}
	for _, item := range arrAt(fixtureJSON(t, name), "/items") {
		out = append(out, Normalize(kind, item, resourceNow()))
	}
	return out
}
func byName(t *testing.T, rows []Row, name string) Row {
	t.Helper()
	for _, r := range rows {
		if r.Name == name {
			return r
		}
	}
	t.Fatal("missing row", name)
	return Row{}
}
func parsed(t *testing.T, text string) any {
	t.Helper()
	v, e := ParseJSON(text)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func eqPointer[T comparable](t *testing.T, got *T, want T) {
	t.Helper()
	if got == nil || *got != want {
		t.Fatal(got, want)
	}
}

func TestResourcePodAndWorkloadSourceFixtures(t *testing.T) {
	rows := rowsFrom(t, Pods, "pods")
	r := byName(t, rows, "web-5d4c-abcde")
	if r.Status != "Running" || r.AgeSeconds != 7200 || r.Labels["app"] != "web" || r.Extra["qos"] != "Burstable" {
		t.Fatal(r)
	}
	eqPointer(t, r.Ready, "2/2")
	eqPointer(t, r.Restarts, int64(3))
	eqPointer(t, r.Health, HealthOK)
	eqPointer(t, r.Node, "ip-10-0-1-5")
	eqPointer(t, r.IP, "10.244.1.7")
	if !reflect.DeepEqual(r.Images, []string{"registry/web:1.2.3", "registry/sidecar:0.9"}) {
		t.Fatal(r.Images)
	}
	for _, tc := range []struct {
		name, status, ready string
		health              Health
		restarts            int64
	}{{"worker-crash", "CrashLoopBackOff", "0/1", HealthBad, 17}, {"api-pending", "Pending", "0/1", HealthProgressing, 0}, {"old-terminating", "Terminating", "1/1", HealthWarn, 0}, {"report-1-xyz", "Completed", "0/1", HealthOK, 0}, {"img-broken", "ImagePullBackOff", "0/1", HealthBad, 3}, {"init-wait", "Init:0/1", "0/1", HealthProgressing, 0}} {
		r := byName(t, rows, tc.name)
		if r.Status != tc.status {
			t.Fatal(tc, r)
		}
		eqPointer(t, r.Health, tc.health)
		eqPointer(t, r.Ready, tc.ready)
		eqPointer(t, r.Restarts, tc.restarts)
	}
	if byName(t, rows, "api-pending").Node != nil {
		t.Fatal("pending node not absent")
	}
	if !strings.Contains(byName(t, rows, "worker-crash").Extra["message"], "back-off") {
		t.Fatal("waiting message lost")
	}
	workloads := rowsFrom(t, Deployments, "deployments")
	for _, tc := range []struct {
		name, status, ready string
		health              Health
	}{{"web", "Available", "3/3", HealthOK}, {"api", "Updating", "2/4", HealthProgressing}, {"broken", "Failed", "0/2", HealthBad}, {"parked", "ScaledDown", "0/0", HealthWarn}} {
		r := byName(t, workloads, tc.name)
		if r.Status != tc.status {
			t.Fatal(tc, r)
		}
		eqPointer(t, r.Health, tc.health)
		eqPointer(t, r.Ready, tc.ready)
	}
	if byName(t, workloads, "broken").Extra["reason"] != "ProgressDeadlineExceeded" || byName(t, workloads, "parked").Extra["paused"] != "true" {
		t.Fatal(workloads)
	}
	images := Normalize(Pods, parsed(t, `{"spec":{"containers":[{"image":"app:1"},{"image":"envoy:2"},{"image":"app:1"}]}}`), resourceNow()).Images
	if !reflect.DeepEqual(images, []string{"app:1", "envoy:2"}) {
		t.Fatal(images)
	}
}

func TestResourceArgoSecretsAndMetricsSourceFixtures(t *testing.T) {
	rollouts := rowsFrom(t, Rollouts, "rollouts")
	r := byName(t, rollouts, "checkout")
	if r.Status != "Paused" || r.Extra["strategy"] != "canary" || r.Extra["step"] != "1/4" || r.Extra["weight"] != "20" || r.Extra["message"] != "CanaryPauseStep" {
		t.Fatal(r)
	}
	eqPointer(t, r.Ready, "5/5")
	eqPointer(t, r.Health, HealthWarn)
	r = byName(t, rollouts, "payments")
	eqPointer(t, r.Health, HealthOK)
	if r.Extra["strategy"] != "blueGreen" || r.Extra["step"] != "" {
		t.Fatal(r)
	}
	r = rowsFrom(t, Applications, "applications")[0]
	eqPointer(t, r.Health, HealthWarn)
	for key, want := range map[string]string{"sync": "OutOfSync", "health": "Healthy", "revision": "01234567", "repo": "https://github.com/acme/deploy.git", "path": "apps/shop/overlays/prod", "dest_ns": "shop", "operation": "Succeeded", "target_revision": "main"} {
		if r.Extra[key] != want {
			t.Fatal(key, r.Extra)
		}
	}
	r = rowsFrom(t, Secrets, "secret_list")[0]
	raw, _ := json.Marshal(r)
	if r.Status != "Opaque" || r.Extra["keys"] != "password,username" || strings.Contains(string(raw), "aHVudGVyMg==") {
		t.Fatal(r, string(raw))
	}
	manifest := SanitizeManifest(arrAt(fixtureJSON(t, "secret_list"), "/items")[0])
	raw, _ = json.Marshal(manifest)
	if strings.Contains(string(raw), "aHVudGVyMg==") || strings.Contains(string(raw), "managedFields") || strAt(manifest, "/data/password") != "<redacted>" {
		t.Fatal(string(raw))
	}
	rows := rowsFrom(t, Pods, "pods")
	metrics := ParsePodMetrics(fixtureJSON(t, "pod_metrics"))
	if len(metrics) != 2 || metrics[0].CPUMillicores != 252 {
		t.Fatal(metrics)
	}
	MergePodMetrics(rows, metrics)
	eqPointer(t, byName(t, rows, "web-5d4c-abcde").CPU, int64(252))
	eqPointer(t, byName(t, rows, "worker-crash").Mem, int64(1<<30))
	if byName(t, rows, "api-pending").CPU != nil {
		t.Fatal("missing metric invented")
	}
	containers := PodContainers(arrAt(fixtureJSON(t, "pods"), "/items")[5])
	if len(containers) != 2 || !containers[0].Init || containers[0].Name != "init-db" || containers[0].State != "terminated:Completed" || containers[0].Restarts != 3 || containers[1].Init || containers[1].State != "waiting:ImagePullBackOff" || containers[1].Ready {
		t.Fatal(containers)
	}
}

func TestResourceQuantitiesNodesEventsNamesKindsAndFilter(t *testing.T) {
	for q, want := range map[string]int64{"250m": 250, "1": 1000, "1.5": 1500, "1500u": 2, "12345678n": 12} {
		eqPointer(t, ParseCPUMillicores(q), want)
	}
	if ParseCPUMillicores("x") != nil {
		t.Fatal("invalid CPU accepted")
	}
	for q, want := range map[string]int64{"128Mi": 128 * 1024 * 1024, "1Gi": 1 << 30, "20480Ki": 20480 * 1024, "1000000": 1000000, "1G": 1000000000, "1e3": 1000, "8000000Ki": 8000000 * 1024} {
		eqPointer(t, ParseMemBytes(q), want)
	}
	nodes := []NodeRow{}
	for _, item := range arrAt(fixtureJSON(t, "nodes"), "/items") {
		nodes = append(nodes, NormalizeNode(item, resourceNow()))
	}
	if nodes[0].Status != "Ready" || nodes[0].Roles != "control-plane" || nodes[0].Version != "v1.30.2" || nodes[0].CPUCapacity != 8000 || nodes[0].MemCapacity != 16<<30 || nodes[1].Status != "NotReady,SchedulingDisabled" || nodes[1].Roles != "<none>" {
		t.Fatal(nodes)
	}
	MergeNodeMetrics(nodes, fixtureJSON(t, "node_metrics"))
	eqPointer(t, nodes[0].CPUUsage, int64(1200))
	eqPointer(t, nodes[0].MemUsage, int64(4<<30))
	if nodes[1].CPUUsage != nil {
		t.Fatal(nodes[1])
	}
	events := ParseEvents(parsed(t, `{"items":[{"type":"Normal","reason":"Pulled","count":1,"lastTimestamp":"2026-09-01T10:00:00Z"},{"type":"Warning","reason":"BackOff","count":9,"lastTimestamp":"2026-09-01T11:00:00Z"},{"reason":"Scheduled","eventTime":"2026-09-01T09:00:00Z"}]}`))
	if events[0].Reason != "BackOff" || events[0].Kind != "Warning" || events[0].Count != 9 || events[2].Reason != "Scheduled" || events[2].Count != 1 {
		t.Fatal(events)
	}
	if kind, ok := ParseKind("PVC"); !ok || kind != PVCs || kind.KubectlResource() != "persistentvolumeclaims" {
		t.Fatal(kind, ok)
	}
	if _, ok := ParseKind("nope"); ok {
		t.Fatal("unknown kind")
	}
	if Nodes.Namespaced() {
		t.Fatal("node namespace")
	}
	for _, bad := range []string{"--context=x", "-A", "--server=https://evil.example", "a b", ""} {
		if _, e := getOneArgs(Pods, ptr("shop"), bad); e == nil {
			t.Fatal(bad)
		}
	}
	if got, e := getOneArgs(Pods, ptr("shop"), "web-1"); e != nil || !reflect.DeepEqual(got, []string{"get", "pods", "-o", "json", "--namespace=shop", "--", "web-1"}) {
		t.Fatal(got, e)
	}
	rows := rowsFrom(t, Pods, "pods")
	if !MatchesQuery(byName(t, rows, "worker-crash"), "crashloop") || !MatchesQuery(byName(t, rows, "web-5d4c-abcde"), "sidecar:0.9") || MatchesQuery(byName(t, rows, "web-5d4c-abcde"), "app=web") || MatchesQuery(byName(t, rows, "api-pending"), "zzz") || !MatchesQuery(byName(t, rows, "api-pending"), "  ") {
		t.Fatal("query semantics")
	}
}

func TestOtherResourceKindsSourceRows(t *testing.T) {
	for _, tc := range []struct {
		kind         Kind
		json, status string
		health       Health
		extra        map[string]string
	}{
		{Services, `{"spec":{"type":"LoadBalancer","clusterIP":"10.0.0.5","ports":[{"port":80,"nodePort":30080}],"selector":{"app":"web"}},"status":{"loadBalancer":{"ingress":[{"hostname":"abc.elb.amazonaws.com"}]}}}`, "LoadBalancer", HealthOK, map[string]string{"ports": "80:30080/TCP", "external_ip": "abc.elb.amazonaws.com", "selector": "app=web"}},
		{CronJobs, `{"spec":{"schedule":"0 2 * * *","suspend":true}}`, "Suspended", HealthWarn, map[string]string{"schedule": "0 2 * * *"}},
		{Jobs, `{"spec":{"completions":2},"status":{"succeeded":2,"startTime":"2026-09-01T00:00:00Z","completionTime":"2026-09-01T00:01:30Z","conditions":[{"type":"Complete","status":"True"}]}}`, "Complete", HealthOK, map[string]string{"completions": "2/2", "duration_seconds": "90"}},
		{PVCs, `{"spec":{"storageClassName":"gp3","accessModes":["ReadWriteOnce"]},"status":{"phase":"Bound","capacity":{"storage":"10Gi"}}}`, "Bound", HealthOK, map[string]string{"capacity": "10Gi", "access_modes": "ReadWriteOnce"}},
		{HPAs, `{"spec":{"minReplicas":2,"maxReplicas":10,"scaleTargetRef":{"kind":"Deployment","name":"web"},"metrics":[{"resource":{"name":"cpu","target":{"averageUtilization":80}}}]},"status":{"currentReplicas":10,"desiredReplicas":10,"currentMetrics":[{"resource":{"current":{"averageUtilization":93}}}]}}`, "10/10", HealthWarn, map[string]string{"reference": "Deployment/web", "targets": "cpu: 93%/80%"}},
		{Ingresses, `{"spec":{"rules":[{"host":"shop.example.com"}],"tls":[{}]},"status":{"loadBalancer":{"ingress":[{"ip":"1.2.3.4"}]}}}`, "Ready", HealthOK, map[string]string{"hosts": "shop.example.com", "address": "1.2.3.4", "tls": "true"}},
		{ConfigMaps, `{"data":{"a":"1","b":"2"},"binaryData":{"c":"AA=="}}`, "3 keys", HealthOK, map[string]string{"keys": "a,b,c"}},
		{DaemonSets, `{"status":{"desiredNumberScheduled":3,"updatedNumberScheduled":3,"numberReady":2,"numberAvailable":2}}`, "Progressing", HealthProgressing, nil},
		{ReplicaSets, `{"spec":{"replicas":0},"status":{"replicas":0}}`, "Inactive", HealthOK, nil},
		{StatefulSets, `{"spec":{"replicas":2},"status":{"updatedReplicas":2,"readyReplicas":2}}`, "Available", HealthOK, nil},
		{Namespaces, `{"status":{"phase":"Active"}}`, "Active", HealthOK, nil},
		{Events, `{"metadata":{"creationTimestamp":"2026-09-01T11:00:00Z"},"type":"Warning","count":4,"lastTimestamp":"2026-09-01T11:59:00Z","involvedObject":{"kind":"Pod","name":"web-1"}}`, "Warning", HealthWarn, map[string]string{"object": "Pod/web-1", "count": "4"}},
	} {
		r := Normalize(tc.kind, parsed(t, tc.json), resourceNow())
		if r.Status != tc.status {
			t.Fatal(tc.kind, r)
		}
		eqPointer(t, r.Health, tc.health)
		for k, want := range tc.extra {
			if r.Extra[k] != want {
				t.Fatal(tc.kind, k, r.Extra, want)
			}
		}
	}
}

func TestCPUQuantityUsesSourceDivisionBeforeRounding(t *testing.T) {
	// resources.rs uses n / 1000 for microcores. Multiplying by .001 changes
	// this half-way rounding boundary and reports 33 instead of the source 32.
	got := ParseCPUMillicores("32499.999999999996u")
	if got == nil {
		t.Fatal("missing quantity")
	}
	if *got != 32 {
		t.Fatalf("source32 microcore rounding, got%d", *got)
	}
}
