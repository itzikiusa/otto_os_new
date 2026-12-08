package monitor

import (
	"encoding/json"
	"fmt"
	"math"
	"otto/internal/k8s"
	"reflect"
	"strings"
	"testing"
)

func ptr[T any](v T) *T { return &v }
func probeConfig() Config {
	c := DefaultConfig()
	c.Enabled = true
	c.Probes = []Probe{{Name: "info", Port: ptr(uint16(9000)), Path: "/actuator/info", Format: JSON, Mappings: []Mapping{}, Include: []string{}, Exclude: []string{}, TimeoutMS: 3000}}
	return c
}
func TestSourceGlobSelectorAndExclusions(t *testing.T) {
	for _, tc := range []struct {
		p, s string
		want bool
	}{{"*-confsrv-*", "gowithdrawal-confsrv-sh4sn", true}, {"kube-*", "kube-system", true}, {"kube-*", "mscasino", false}, {"frb-?????", "frb-12345", true}, {"frb-?????", "frb-1234", false}, {"*", "", true}, {"a*b*c", "aXXbYYc", true}, {"a*b*c", "aXXbYY", false}, {"exact", "exact", true}, {"?", "é", true}, {"??", "é", false}, {"A*", "a", false}} {
		if got := GlobMatch(tc.p, tc.s); got != tc.want {
			t.Fatal(tc, got)
		}
	}
	labels := map[string]string{"app": "frb", "tier": "job"}
	for _, s := range []string{"app=frb,tier!=web", "app", "!missing", "", " missing!=x ", " app=frb ,, tier "} {
		if !LabelSelectorMatches(s, labels) {
			t.Fatal(s)
		}
	}
	for _, s := range []string{"app=web", "missing", "!app"} {
		if LabelSelectorMatches(s, labels) {
			t.Fatal(s)
		}
	}
	p := PodRef{Namespace: "mscasino", Name: "gowithdrawal-confsrv-sh4sn", WorkloadKind: "CronJob", Workload: "gowithdrawal-confsrv", Labels: labels}
	for _, ex := range []Exclusion{{Kind: "pod", Pattern: "*-confsrv-*"}, {Kind: "workload", Pattern: "cronjob:*"}, {Kind: "label", Selector: "tier=job"}} {
		if !IsExcluded([]Exclusion{ex}, p) {
			t.Fatal(ex)
		}
	}
	if IsExcluded([]Exclusion{{Kind: "namespace", Pattern: "kube-*"}}, p) || IsExcluded(nil, p) {
		t.Fatal("unexpected exclusion")
	}
}
func TestSourceConfigValidationAndOrder(t *testing.T) {
	if err := probeConfig().Validate(ptr("mscasino")); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*Config){
		func(c *Config) { c.IntervalSecs = 5 }, func(c *Config) { c.Probes[0].Path = "actuator" }, func(c *Config) { c.RetentionDays = 91 }, func(c *Config) { c.Concurrency = 0 }, func(c *Config) { c.SeriesCap = 99 }, func(c *Config) { c.SeriesCap = 10001 },
		func(c *Config) { c.Probes = make([]Probe, 11) }, func(c *Config) { c.Probes = []Probe{c.Probes[0], c.Probes[0]} },
		func(c *Config) { c.Probes[0].Mappings = []Mapping{{Field: "x"}} }, func(c *Config) { c.Probes[0].Mappings = []Mapping{{Field: "x", Metric: ptr("bad name")}} },
		func(c *Config) { c.Probes[0].Port = ptr(uint16(0)) }, func(c *Config) { c.Probes[0].TimeoutMS = 99 }, func(c *Config) { c.Exclusions = []Exclusion{{Kind: "namespace", Pattern: " "}} }, func(c *Config) { c.Exclusions = []Exclusion{{Kind: "label", Selector: " "}} },
		func(c *Config) { c.Probes[0].Mappings = make([]Mapping, 201) },
	} {
		c := probeConfig()
		change(&c)
		if err := c.Validate(ptr("ns")); err == nil {
			t.Fatal(c)
		}
	}
	for _, bad := range []string{"/../../api/v1/secrets", "/a/%2e%2e/b", "/a%2Fb", "//evil.example/x", "/http://x", "/a b", "/m#frag"} {
		c := probeConfig()
		c.Probes[0].Path = bad
		if err := c.Validate(ptr("ns")); err == nil {
			t.Fatal(bad)
		}
	}
	c := probeConfig()
	c.Probes[0].Path = "/actuator/prometheus?x=1"
	if err := c.Validate(ptr("ns")); err != nil {
		t.Fatal(err)
	}
	c = probeConfig()
	if err := c.Validate(nil); err == nil {
		t.Fatal("missing namespaces")
	}
	c.Namespaces = []string{"groove"}
	if err := c.Validate(nil); err != nil {
		t.Fatal(err)
	}
	c.Namespaces = []string{" a ", "a", "b", "a", " ", "a"}
	if got := c.EffectiveNamespaces(nil); !reflect.DeepEqual(got, []string{"a", "b", "a"}) {
		t.Fatal("source only consecutive dedup", got)
	}
	c.Namespaces = nil
	if got := c.EffectiveNamespaces(ptr(" mscasino ")); !reflect.DeepEqual(got, []string{"mscasino"}) {
		t.Fatal(got)
	}
	for _, name := range []string{"1foo", "foo:bar.baz_2"} {
		if !MetricNameOK(name) {
			t.Fatal(name)
		}
	}
	for _, name := range []string{"", "é", "foo-bar", strings.Repeat("a", 129)} {
		if MetricNameOK(name) {
			t.Fatal(name)
		}
	}
}
func TestSourcePresetsAndSQLiteRoundTrip(t *testing.T) {
	presets := Presets()
	if len(presets) != 3 {
		t.Fatal(presets)
	}
	for _, p := range presets {
		c := probeConfig()
		c.Probes = p.Probes
		if err := c.Validate(ptr("ns")); err != nil {
			t.Fatal(p.ID, err)
		}
	}
	if presets[0].ID != "go_actuator" || presets[0].Title != "Go actuator (Otto services)" || presets[0].Probes[1].Path != "/actuator/prometheus" {
		t.Fatal(presets[0])
	}
	c := probeConfig()
	row := ToRow("c1", c)
	if got := FromRow(row); !reflect.DeepEqual(got, c) {
		t.Fatal(got, c)
	}
	row = k8s.DefaultMonitorConfig("c1")
	row.Probes = json.RawMessage(`"not-an-array"`)
	row.Namespaces = json.RawMessage(`["a",1]`)
	row.Exclusions = json.RawMessage(`[{"kind":"wrong"}]`)
	row.IntervalSecs = -1
	row.Concurrency = math.MaxInt64
	row.Transport = "unknown"
	got := FromRow(row)
	if len(got.Probes) != 0 || len(got.Namespaces) != 0 || len(got.Exclusions) != 0 || got.IntervalSecs != 0 || got.Concurrency != math.MaxUint32 || got.Transport != Auto {
		t.Fatal(got)
	}
}
func TestSourceTypedJSONDefaultsShapesAndStrictness(t *testing.T) {
	var probe Probe
	if err := json.Unmarshal([]byte(`{"name":"info","path":"/info","format":"json"}`), &probe); err != nil || probe.TimeoutMS != 3000 || probe.Mappings == nil || probe.Include == nil || probe.Exclude == nil {
		t.Fatal(probe, err)
	}
	if err := json.Unmarshal([]byte(`["info",null,"/info","json"]`), &probe); err != nil || probe.TimeoutMS != 3000 {
		t.Fatal(probe, err)
	}
	for _, raw := range []string{`{"name":"x","path":"/","format":"Json"}`, `{"name":"x","path":"/","format":"json","timeout_ms":null}`, `{"name":"x","name":"y","path":"/","format":"json"}`, `{"name":"x","path":"/","format":"json","port":65536}`, `{"name":"x","path":"/","format":"json","port":1.0}`} {
		if err := json.Unmarshal([]byte(raw), &probe); err == nil {
			t.Fatal(raw)
		}
	}
	var mapping Mapping
	if err := json.Unmarshal([]byte(`{"field":"x","metric":"m"}`), &mapping); err != nil || mapping.Unit != Number {
		t.Fatal(mapping, err)
	}
	for _, raw := range []string{`{"kind":"label","selector":"tier=job"}`, `{"kind":"pod","match":"*-x"}`} {
		var e Exclusion
		if err := json.Unmarshal([]byte(raw), &e); err != nil {
			t.Fatal(e, err)
		}
		out, _ := json.Marshal(e)
		if string(out) != raw {
			t.Fatal(string(out), raw)
		}
	}
	for _, raw := range []string{`{"kind":"pod"}`, `{"kind":"label","match":"x"}`, `{"kind":"Pod","match":"x"}`, `["pod","x"]`} {
		var ex Exclusion
		if err := json.Unmarshal([]byte(raw), &ex); err == nil {
			t.Fatal(raw)
		}
	}
	var c Config
	raw := `{"enabled":false,"interval_secs":60,"concurrency":8,"retention_days":14}`
	if err := json.Unmarshal([]byte(raw), &c); err != nil || c.SeriesCap != 1500 || !c.MetricsServer || c.Transport != Auto || c.RequestLabels || c.Probes == nil || c.Namespaces == nil {
		t.Fatal(c, err)
	}
	for _, raw := range []string{`{}`, `{"enabled":false,"interval_secs":60,"concurrency":8,"retention_days":14,"transport":"AUTO"}`, `{"enabled":false,"interval_secs":-1,"concurrency":8,"retention_days":14}`} {
		if err := json.Unmarshal([]byte(raw), &c); err == nil {
			t.Fatal(raw)
		}
	}
	b, err := json.Marshal(Probe{Name: "x", Path: "/", Format: Health, TimeoutMS: 3000})
	if err != nil || strings.Contains(string(b), `"port"`) || strings.Contains(string(b), "null") {
		t.Fatal(string(b), err)
	}
	if row := ToRow("x", DefaultConfig()); row.Transport != "auto" || string(row.Probes) != "[]" || string(row.Namespaces) != "[]" {
		t.Fatal(fmt.Sprint(row))
	}
}

func TestSourceFromValueRowsCollapseDuplicatesBeforeTypedDecode(t *testing.T) {
	row := k8s.DefaultMonitorConfig("c")
	row.Probes = json.RawMessage(`[{"name":"before","name":"after","path":"/","format":"json"}]`)
	row.Exclusions = json.RawMessage(`[{"kind":"wrong","kind":"pod","match":"api*"}]`)
	got := FromRow(row)
	if len(got.Probes) != 1 || got.Probes[0].Name != "after" || len(got.Exclusions) != 1 || got.Exclusions[0].Kind != "pod" {
		t.Fatal(got)
	}
}
