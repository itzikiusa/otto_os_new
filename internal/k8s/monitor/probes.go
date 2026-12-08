package monitor

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"otto/internal/core"
	"otto/internal/k8s"
	"otto/internal/serdejson"
	"strings"
)

const MaxProbes = 10
const MaxMappings = 200
const MinInterval uint32 = 15
const MaxInterval uint32 = 3600
const MaxConcurrency uint32 = 32
const MaxRetentionDays uint32 = 90
const DefaultTimeoutMS uint64 = 3000
const MinSeriesCap uint32 = 100
const MaxSeriesCap uint32 = 10000
const DefaultSeriesCap uint32 = 1500

type ProbeFormat string

const (
	Prometheus ProbeFormat = "prometheus"
	JSON       ProbeFormat = "json"
	Health     ProbeFormat = "health"
)

func (f *ProbeFormat) UnmarshalJSON(raw []byte) error {
	v, e := serdejson.ParseEnum(raw, []string{"prometheus", "json", "health"})
	if e == nil {
		*f = ProbeFormat(v)
	}
	return e
}

type Unit string

const (
	Number        Unit = "number"
	Bytes         Unit = "bytes"
	BytesHuman    Unit = "bytes_human"
	DurationHuman Unit = "duration_human"
	Percent       Unit = "percent"
)

func (u *Unit) UnmarshalJSON(raw []byte) error {
	v, e := serdejson.ParseEnum(raw, []string{"number", "bytes", "bytes_human", "duration_human", "percent"})
	if e == nil {
		*u = Unit(v)
	}
	return e
}

type Mapping struct {
	Field  string  `json:"field"`
	Metric *string `json:"metric,omitempty"`
	Label  *string `json:"label,omitempty"`
	Unit   Unit    `json:"unit"`
}
type Probe struct {
	Name      string      `json:"name"`
	Port      *uint16     `json:"port,omitempty"`
	Path      string      `json:"path"`
	Format    ProbeFormat `json:"format"`
	Mappings  []Mapping   `json:"mappings"`
	Include   []string    `json:"include"`
	Exclude   []string    `json:"exclude"`
	TimeoutMS uint64      `json:"timeout_ms"`
}
type Exclusion struct {
	Kind              string
	Pattern, Selector string
}
type Transport string

const (
	Auto        Transport = "auto"
	Proxy       Transport = "proxy"
	PortForward Transport = "port_forward"
)

func (t *Transport) UnmarshalJSON(raw []byte) error {
	v, e := serdejson.ParseEnum(raw, []string{"auto", "proxy", "port_forward"})
	if e == nil {
		*t = Transport(v)
	}
	return e
}

type Config struct {
	Enabled       bool        `json:"enabled"`
	IntervalSecs  uint32      `json:"interval_secs"`
	Namespaces    []string    `json:"namespaces"`
	Probes        []Probe     `json:"probes"`
	Exclusions    []Exclusion `json:"exclusions"`
	Transport     Transport   `json:"transport"`
	Concurrency   uint32      `json:"concurrency"`
	RetentionDays uint32      `json:"retention_days"`
	SeriesCap     uint32      `json:"series_cap"`
	MetricsServer bool        `json:"metrics_server"`
	RequestLabels bool        `json:"request_labels"`
}

func DefaultConfig() Config {
	return Config{IntervalSecs: 60, Namespaces: []string{}, Probes: []Probe{}, Exclusions: []Exclusion{}, Transport: Auto, Concurrency: 8, RetentionDays: 14, SeriesCap: DefaultSeriesCap, MetricsServer: true}
}
func decodeStruct(raw []byte, schema serdejson.Schema, target any) error {
	fields, e := serdejson.Parse(raw, schema)
	if e != nil {
		return e
	}
	wire, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	return json.Unmarshal(wire, target)
}

var mappingSchema = serdejson.Schema{Name: "Mapping", Fields: []serdejson.Field{
	{Name: "field", Kind: serdejson.String, Required: true}, {Name: "metric", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "label", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "unit", Kind: serdejson.Enum, Default: true, Variants: []string{"number", "bytes", "bytes_human", "duration_human", "percent"}},
}}

func (m *Mapping) UnmarshalJSON(raw []byte) error {
	type wire Mapping
	v := wire{Unit: Number}
	if e := decodeStruct(raw, mappingSchema, &v); e != nil {
		return e
	}
	*m = Mapping(v)
	return nil
}
func (m Mapping) MarshalJSON() ([]byte, error) {
	type wire Mapping
	if m.Unit == "" {
		m.Unit = Number
	}
	return json.Marshal(wire(m))
}

var probeSchema = serdejson.Schema{Name: "Probe", Fields: []serdejson.Field{
	{Name: "name", Kind: serdejson.String, Required: true},
	{Name: "port", Kind: serdejson.Uint32, Nullable: true, Default: true, Validate: func(raw json.RawMessage) error {
		var n uint32
		if e := json.Unmarshal(raw, &n); e != nil {
			return e
		}
		if n > 65535 {
			return fmt.Errorf("invalid value: integer `%d`, expected u16", n)
		}
		return nil
	}},
	{Name: "path", Kind: serdejson.String, Required: true},
	{Name: "format", Kind: serdejson.Enum, Required: true, Variants: []string{"prometheus", "json", "health"}},
	{Name: "mappings", Kind: serdejson.Array, Default: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &mappingSchema}},
	{Name: "include", Kind: serdejson.Array, Default: true, Element: &serdejson.Field{Kind: serdejson.String}},
	{Name: "exclude", Kind: serdejson.Array, Default: true, Element: &serdejson.Field{Kind: serdejson.String}},
	{Name: "timeout_ms", Kind: serdejson.Uint64, Default: true},
}}

func (p *Probe) UnmarshalJSON(raw []byte) error {
	type wire Probe
	v := wire{TimeoutMS: DefaultTimeoutMS, Mappings: []Mapping{}, Include: []string{}, Exclude: []string{}}
	if e := decodeStruct(raw, probeSchema, &v); e != nil {
		return e
	}
	*p = Probe(v)
	return nil
}
func (p Probe) MarshalJSON() ([]byte, error) {
	type wire Probe
	if p.Mappings == nil {
		p.Mappings = []Mapping{}
	}
	if p.Include == nil {
		p.Include = []string{}
	}
	if p.Exclude == nil {
		p.Exclude = []string{}
	}
	return json.Marshal(wire(p))
}
func (e *Exclusion) UnmarshalJSON(raw []byte) error {
	// Internally tagged Serde buffers Content, including unknown fields; validate
	// its Value rules without collapsing duplicate keys before the typed parse.
	if _, err := serdejson.ParseValue(raw); err != nil {
		return err
	}
	if b := bytes.TrimSpace(raw); len(b) == 0 || b[0] != '{' {
		return fmt.Errorf("invalid type: expected internally tagged Exclusion")
	}
	schema := serdejson.Schema{Name: "Exclusion", Fields: []serdejson.Field{{Name: "kind", Kind: serdejson.String, Required: true}}}
	fields, err := serdejson.Parse(raw, schema)
	if err != nil {
		return err
	}
	var kind string
	if err := json.Unmarshal(fields["kind"], &kind); err != nil {
		return err
	}
	key := "match"
	switch kind {
	case "namespace", "pod", "workload":
	case "label":
		key = "selector"
	default:
		return fmt.Errorf("unknown variant `%s`, expected namespace, pod, label or workload", kind)
	}
	schema.Fields = append(schema.Fields, serdejson.Field{Name: key, Kind: serdejson.String, Required: true})
	fields, err = serdejson.Parse(raw, schema)
	if err != nil {
		return err
	}
	var value string
	if err := json.Unmarshal(fields[key], &value); err != nil {
		return err
	}
	*e = Exclusion{Kind: kind}
	if key == "match" {
		e.Pattern = value
	} else {
		e.Selector = value
	}
	return nil
}
func (e Exclusion) MarshalJSON() ([]byte, error) {
	switch e.Kind {
	case "namespace", "pod", "workload":
		return json.Marshal(struct {
			Kind    string `json:"kind"`
			Pattern string `json:"match"`
		}{e.Kind, e.Pattern})
	case "label":
		return json.Marshal(struct {
			Kind     string `json:"kind"`
			Selector string `json:"selector"`
		}{e.Kind, e.Selector})
	}
	return nil, fmt.Errorf("unknown exclusion kind %q", e.Kind)
}

var configSchema = serdejson.Schema{Name: "MonitorConfig", Fields: []serdejson.Field{
	{Name: "enabled", Kind: serdejson.Bool, Required: true}, {Name: "interval_secs", Kind: serdejson.Uint32, Required: true},
	{Name: "namespaces", Kind: serdejson.Array, Default: true, Element: &serdejson.Field{Kind: serdejson.String}},
	{Name: "probes", Kind: serdejson.Array, Default: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &probeSchema}},
	{Name: "exclusions", Kind: serdejson.Array, Default: true, Element: &serdejson.Field{Kind: serdejson.Value, Validate: func(raw json.RawMessage) error { var e Exclusion; return json.Unmarshal(raw, &e) }}},
	{Name: "transport", Kind: serdejson.Enum, Default: true, Variants: []string{"auto", "proxy", "port_forward"}},
	{Name: "concurrency", Kind: serdejson.Uint32, Required: true}, {Name: "retention_days", Kind: serdejson.Uint32, Required: true},
	{Name: "series_cap", Kind: serdejson.Uint32, Default: true}, {Name: "metrics_server", Kind: serdejson.Bool, Default: true}, {Name: "request_labels", Kind: serdejson.Bool, Default: true},
}}

func (c *Config) UnmarshalJSON(raw []byte) error {
	type wire Config
	v := wire(DefaultConfig())
	if e := decodeStruct(raw, configSchema, &v); e != nil {
		return e
	}
	*c = Config(v)
	return nil
}
func (c Config) MarshalJSON() ([]byte, error) {
	type wire Config
	if c.Namespaces == nil {
		c.Namespaces = []string{}
	}
	if c.Probes == nil {
		c.Probes = []Probe{}
	}
	if c.Exclusions == nil {
		c.Exclusions = []Exclusion{}
	}
	if c.Transport == "" {
		c.Transport = Auto
	}
	return json.Marshal(wire(c))
}
func (c Config) Validate(clusterDefaultNS *string) error {
	invalid := func(s string) error { return core.Error{Kind: core.Invalid, Detail: s} }
	if c.IntervalSecs < MinInterval || c.IntervalSecs > MaxInterval {
		return invalid(fmt.Sprintf("interval_secs must be %d..%d", MinInterval, MaxInterval))
	}
	if c.Concurrency < 1 || c.Concurrency > MaxConcurrency {
		return invalid(fmt.Sprintf("concurrency must be 1..%d", MaxConcurrency))
	}
	if c.RetentionDays < 1 || c.RetentionDays > MaxRetentionDays {
		return invalid(fmt.Sprintf("retention_days must be 1..%d", MaxRetentionDays))
	}
	if c.SeriesCap < MinSeriesCap || c.SeriesCap > MaxSeriesCap {
		return invalid(fmt.Sprintf("series_cap must be %d..%d", MinSeriesCap, MaxSeriesCap))
	}
	if len(c.Probes) > MaxProbes {
		return invalid(fmt.Sprintf("at most %d probes", MaxProbes))
	}
	count := 0
	for _, p := range c.Probes {
		count += len(p.Mappings)
	}
	if count > MaxMappings {
		return invalid(fmt.Sprintf("at most %d mappings in total", MaxMappings))
	}
	names := map[string]bool{}
	for _, p := range c.Probes {
		name := strings.TrimSpace(p.Name)
		if name == "" {
			return invalid("probe name is required")
		}
		if names[name] {
			return invalid(fmt.Sprintf("duplicate probe name '%s'", name))
		}
		names[name] = true
		if !strings.HasPrefix(p.Path, "/") {
			return invalid(fmt.Sprintf("probe '%s': path must start with '/'", name))
		}
		if e := k8s.ValidatePodHTTPPath(p.Path); e != nil {
			return invalid(fmt.Sprintf("probe '%s': %s", name, e))
		}
		if p.Port != nil && *p.Port == 0 {
			return invalid(fmt.Sprintf("probe '%s': port must be 1..65535", name))
		}
		if p.TimeoutMS < 100 || p.TimeoutMS > 30000 {
			return invalid(fmt.Sprintf("probe '%s': timeout_ms must be 100..30000", name))
		}
		for _, m := range p.Mappings {
			if strings.TrimSpace(m.Field) == "" {
				return invalid(fmt.Sprintf("probe '%s': mapping field is required", name))
			}
			if m.Metric == nil && m.Label == nil {
				return invalid(fmt.Sprintf("probe '%s': mapping '%s' needs a metric or a label", name, m.Field))
			}
			if m.Metric != nil && !MetricNameOK(*m.Metric) {
				return invalid(fmt.Sprintf("probe '%s': bad metric name '%s'", name, *m.Metric))
			}
		}
	}
	for _, e := range c.Exclusions {
		if e.Kind == "label" {
			if strings.TrimSpace(e.Selector) == "" {
				return invalid("exclusion selector is required")
			}
		} else if strings.TrimSpace(e.Pattern) == "" {
			return invalid("exclusion pattern is required")
		}
	}
	if len(c.EffectiveNamespaces(clusterDefaultNS)) == 0 {
		return invalid("namespaces are required: the cluster has no default namespace")
	}
	return nil
}
func (c Config) EffectiveNamespaces(clusterDefaultNS *string) []string {
	out := []string{}
	for _, n := range c.Namespaces {
		n = strings.TrimSpace(n)
		if n != "" && (len(out) == 0 || out[len(out)-1] != n) {
			out = append(out, n)
		}
	}
	if len(out) == 0 && clusterDefaultNS != nil {
		if n := strings.TrimSpace(*clusterDefaultNS); n != "" {
			out = append(out, n)
		}
	}
	return out
}
func MetricNameOK(s string) bool {
	if len(s) == 0 || len(s) > 128 {
		return false
	}
	for _, b := range []byte(s) {
		if !(b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '_' || b == ':' || b == '.') {
			return false
		}
	}
	return true
}
func GlobMatch(pattern, text string) bool {
	p, t := []rune(pattern), []rune(text)
	pi, ti, star, mark := 0, 0, -1, 0
	for ti < len(t) {
		if pi < len(p) && (p[pi] == '?' || p[pi] == t[ti]) {
			pi++
			ti++
		} else if pi < len(p) && p[pi] == '*' {
			star = pi
			mark = ti
			pi++
		} else if star >= 0 {
			pi = star + 1
			mark++
			ti = mark
		} else {
			return false
		}
	}
	for pi < len(p) && p[pi] == '*' {
		pi++
	}
	return pi == len(p)
}
func LabelSelectorMatches(selector string, labels map[string]string) bool {
	for _, term := range strings.Split(selector, ",") {
		term = strings.TrimSpace(term)
		if term == "" {
			continue
		}
		if k, v, ok := strings.Cut(term, "!="); ok {
			if got, exists := labels[strings.TrimSpace(k)]; exists && got == strings.TrimSpace(v) {
				return false
			}
		} else if k, v, ok := strings.Cut(term, "="); ok {
			if got, exists := labels[strings.TrimSpace(k)]; !exists || got != strings.TrimSpace(v) {
				return false
			}
		} else if k, ok := strings.CutPrefix(term, "!"); ok {
			if _, exists := labels[strings.TrimSpace(k)]; exists {
				return false
			}
		} else {
			if _, exists := labels[term]; !exists {
				return false
			}
		}
	}
	return true
}

type PodRef struct {
	Namespace, Name, WorkloadKind, Workload string
	Labels                                  map[string]string
}

func IsExcluded(exclusions []Exclusion, p PodRef) bool {
	for _, e := range exclusions {
		match := false
		switch e.Kind {
		case "namespace":
			match = GlobMatch(e.Pattern, p.Namespace)
		case "pod":
			match = GlobMatch(e.Pattern, p.Name)
		case "label":
			match = LabelSelectorMatches(e.Selector, p.Labels)
		case "workload":
			kind := []byte(p.WorkloadKind)
			for i, b := range kind {
				if b >= 'A' && b <= 'Z' {
					kind[i] = b + 32
				}
			}
			match = GlobMatch(e.Pattern, string(kind)+":"+p.Workload)
		}
		if match {
			return true
		}
	}
	return false
}

type Preset struct {
	ID, Title string
	Probes    []Probe
}

func newProbe(name string, port *uint16, path string, format ProbeFormat) Probe {
	return Probe{Name: name, Port: port, Path: path, Format: format, Mappings: []Mapping{}, Include: []string{}, Exclude: []string{}, TimeoutMS: DefaultTimeoutMS}
}
func Presets() []Preset {
	port := uint16(9000)
	mapping := func(field string, metric, label *string, unit Unit) Mapping {
		return Mapping{Field: field, Metric: metric, Label: label, Unit: unit}
	}
	info := newProbe("info", &port, "/actuator/info", JSON)
	info.Mappings = []Mapping{mapping("memory_stats.sys", stringPointer("mem_sys_bytes"), nil, BytesHuman), mapping("memory_stats.alloc", stringPointer("mem_alloc_bytes"), nil, BytesHuman), mapping("go_routines_num", stringPointer("goroutines"), nil, Number), mapping("build_info.version", nil, stringPointer("version"), Number), mapping("build_info.commit", nil, stringPointer("commit"), Number)}
	goProm := newProbe("prom", &port, "/actuator/prometheus", Prometheus)
	goProm.Include = []string{"http_*"}
	springProm := newProbe("prom", nil, "/actuator/prometheus", Prometheus)
	springProm.Include = []string{"process_cpu_usage", "jvm_memory_used_bytes", "jvm_memory_max_bytes", "http_server_requests_seconds_*"}
	return []Preset{{"go_actuator", "Go actuator (Otto services)", []Probe{info, goProm, newProbe("health", &port, "/actuator/health", Health)}}, {"spring_actuator", "Spring Boot actuator", []Probe{springProm, newProbe("health", nil, "/actuator/health", Health)}}, {"plain_metrics", "Plain /metrics", []Probe{newProbe("metrics", nil, "/metrics", Prometheus)}}}
}
func stringPointer(s string) *string { return &s }
func clampU32(n int64) uint32 {
	if n < 0 {
		return 0
	}
	if n > math.MaxUint32 {
		return math.MaxUint32
	}
	return uint32(n)
}
func fromValueList[T any](raw []byte) []T {
	out := []T{}
	canonical, err := serdejson.ParseValue(raw)
	if err != nil {
		return out
	}
	// SQLite JSON columns are first materialized as serde_json::Value;
	// duplicate object keys are therefore last-wins before typed decoding.
	decoder := json.NewDecoder(bytes.NewReader(canonical))
	decoder.UseNumber()
	var value any
	if err = decoder.Decode(&value); err != nil {
		return out
	}
	canonical, err = json.Marshal(value)
	if err != nil {
		return out
	}
	if err = json.Unmarshal(canonical, &out); err != nil || out == nil {
		return []T{}
	}
	return out
}
func FromRow(row k8s.MonitorConfigRow) Config {
	transport := Auto
	switch row.Transport {
	case "proxy":
		transport = Proxy
	case "port_forward":
		transport = PortForward
	}
	return Config{Enabled: row.Enabled, IntervalSecs: clampU32(row.IntervalSecs), Namespaces: fromValueList[string](row.Namespaces), Probes: fromValueList[Probe](row.Probes), Exclusions: fromValueList[Exclusion](row.Exclusions), Transport: transport, Concurrency: clampU32(row.Concurrency), RetentionDays: clampU32(row.RetentionDays), SeriesCap: clampU32(row.SeriesCap), MetricsServer: row.MetricsServer, RequestLabels: row.RequestLabels}
}
func ToRow(cluster string, c Config) k8s.MonitorConfigRow {
	encoded := func(v any) json.RawMessage {
		raw, e := json.Marshal(v)
		if e != nil {
			return json.RawMessage("null")
		}
		return raw
	}
	if c.Namespaces == nil {
		c.Namespaces = []string{}
	}
	if c.Probes == nil {
		c.Probes = []Probe{}
	}
	if c.Exclusions == nil {
		c.Exclusions = []Exclusion{}
	}
	if c.Transport == "" {
		c.Transport = Auto
	}
	return k8s.MonitorConfigRow{ClusterID: cluster, Enabled: c.Enabled, IntervalSecs: int64(c.IntervalSecs), Namespaces: encoded(c.Namespaces), Probes: encoded(c.Probes), Exclusions: encoded(c.Exclusions), Transport: string(c.Transport), Concurrency: int64(c.Concurrency), RetentionDays: int64(c.RetentionDays), SeriesCap: int64(c.SeriesCap), MetricsServer: c.MetricsServer, RequestLabels: c.RequestLabels}
}

// ConfigSchema exposes the same ordered typed visitor used by Config decoding
// to the HTTP extractor; unknown fields must remain IgnoredAny at that boundary.
func ConfigSchema() serdejson.Schema { return configSchema }
