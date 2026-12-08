package resources

import (
	"encoding/json"
	"reflect"
	"strconv"
	"testing"
)

func TestProjectsCompleteNodeListAndMetrics(t *testing.T) {
	nodes := []NodeInput{
		{Name: "control", AgeSeconds: 12, Labels: map[string]string{
			"node-role.kubernetes.io/control-plane": "", "node-role.kubernetes.io/infra": "false",
			"node-role.kubernetes.io/": "ignored", "kubernetes.io/role": "infra", "zone": "one",
		}, Conditions: []Condition{{Type: "Ready", Status: "True"}}, Version: "v1.30.2", CPU: "8", Memory: "16Gi"},
		{Name: "worker", Unschedulable: true, CPU: "1500u", Memory: "1e3"},
	}
	metrics := []Metric{
		{Name: "control", CPU: "1400m", Memory: "9Gi"},
		{Name: "unlisted", CPU: "2m", Memory: "1Ki"},
		{Name: "control", CPU: "1200m", Memory: "4Gi"},
		{Name: "worker", CPU: "malformed", Memory: "0"},
	}
	rows := Nodes(nodes, metrics)
	if len(rows) != 2 || rows[0].Name != "control" || rows[0].Status != "Ready" ||
		rows[0].Roles != "control-plane,infra" || rows[0].Version != "v1.30.2" ||
		rows[0].CPUCapacity != 8000 || rows[0].MemoryCapacity != 16<<30 || rows[0].AgeSeconds != 12 ||
		rows[0].CPUUsage == nil || *rows[0].CPUUsage != 1200 || rows[0].MemoryUsage == nil || *rows[0].MemoryUsage != 4<<30 ||
		!reflect.DeepEqual(rows[0].Labels, nodes[0].Labels) {
		t.Fatalf("incomplete control node: %+v", rows)
	}
	data, err := json.Marshal(rows[1])
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"name":"worker","status":"NotReady,SchedulingDisabled","roles":"<none>","version":"","cpu_capacity":2,"mem_capacity":1000,"mem_usage":0,"age_seconds":0,"labels":{}}`
	var gotFields, wantFields map[string]any
	if json.Unmarshal(data, &gotFields) != nil || json.Unmarshal([]byte(want), &wantFields) != nil ||
		!reflect.DeepEqual(gotFields, wantFields) {
		t.Fatalf("worker JSON %s, want %s", data, want)
	}
}

func BenchmarkNodesProjection1000(b *testing.B) {
	nodes := make([]NodeInput, 1000)
	metrics := make([]Metric, len(nodes))
	for i := range nodes {
		name := "worker-" + strconv.Itoa(i)
		nodes[i] = NodeInput{Name: name, AgeSeconds: 86400, Version: "v1.30.2", CPU: "8", Memory: "16Gi",
			Labels:     map[string]string{"topology.kubernetes.io/region": "fixture", "node-role.kubernetes.io/worker": ""},
			Conditions: []Condition{{Type: "Ready", Status: "True"}}}
		metrics[i] = Metric{Name: name, CPU: "192837465n", Memory: "108212Ki"}
	}
	b.ResetTimer()
	for b.Loop() {
		if rows := Nodes(nodes, metrics); len(rows) != len(nodes) {
			b.Fatal("incomplete node projection")
		}
	}
}

func TestPreservesEmptyListsAndNamespaceFieldNames(t *testing.T) {
	namespaces := Namespaces([]NamespaceInput{{Name: "shop", Phase: "Active", AgeSeconds: 10}, {Name: ""}})
	data, err := json.Marshal(namespaces)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != `[{"name":"shop","status":"Active","age_seconds":10},{"name":"","status":"","age_seconds":0}]` {
		t.Fatalf("namespace rows: %s", data)
	}
	if Nodes(nil, nil) == nil || Namespaces(nil) == nil {
		t.Fatal("encoded empty lists must be []")
	}
}

func TestQuantityMatchesNativeRoundingAndSaturation(t *testing.T) {
	for _, test := range []struct {
		input  string
		scale  map[string]factor
		value  int64
		absent bool
	}{
		{"-1500u", cpuFactors, -2, false}, {"12345678n", cpuFactors, 12, false},
		{"1k", cpuFactors, 1000000, false}, {"1E", memoryFactors, 1000000000000000000, false},
		{" 8e1 ", memoryFactors, 80, false}, {"1e999", memoryFactors, 9223372036854775807, false},
		{"1.2e+", memoryFactors, 0, true}, {"1.2.3Gi", memoryFactors, 0, true},
		{"1Mi", cpuFactors, 0, true}, {"", memoryFactors, 0, true},
	} {
		got, ok := quantity(test.input, test.scale)
		if ok == test.absent || (ok && got != test.value) {
			t.Errorf("quantity(%q) = %d, present=%t, want %d, present=%t", test.input, got, ok, test.value, !test.absent)
		}
	}
}
