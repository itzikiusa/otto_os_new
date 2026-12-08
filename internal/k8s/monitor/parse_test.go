package monitor

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestRustFloatFrozenOracle(t *testing.T) {
	raw, e := os.ReadFile("testdata/rust-f64-parse.json")
	if e != nil {
		t.Fatal(e)
	}
	var oracle struct {
		Cases []struct {
			Input string `json:"input"`
			Bits  string `json:"bits_hex_or_none"`
		} `json:"cases"`
	}
	if e = json.Unmarshal(raw, &oracle); e != nil {
		t.Fatal(e)
	}
	for _, tc := range oracle.Cases {
		got := parseRustFloat(tc.Input)
		if tc.Bits == "None" {
			if got != nil {
				t.Fatal(tc.Input, *got)
			}
			continue
		}
		if got == nil || fmt.Sprintf("%016x", math.Float64bits(*got)) != tc.Bits {
			t.Fatal(tc.Input, got, tc.Bits)
		}
	}
}
func TestSourcePrometheusLabelsEscapesErrorsAndCaps(t *testing.T) {
	text := `# HELP http_requests_total x
# TYPE http_requests_total counter
http_requests_total{method="GET",path="/a\"b",code="200"} 1027 1395066363000
http_requests_total{method="POST"} 3
http_request_duration_seconds_bucket{le="0.1"} 5
http_request_duration_seconds_bucket{le="+Inf"} 9
http_request_duration_seconds_sum 1.5
http_request_duration_seconds_count 9
go_goroutines 84
bad line here
nan_metric NaN
`
	p := ParsePrometheus(text, []string{"http_*"}, nil, 1500)
	if p.ParseErrors != 1 || len(p.Samples) != 6 || p.Capped {
		t.Fatal(p)
	}
	if p.Samples[0].Value != 1027 || p.Samples[0].Labels["path"] != "/a\"b" || p.Samples[0].Labels["code"] != "200" {
		t.Fatal(p.Samples[0])
	}
	p = ParsePrometheus(text, nil, []string{"*_bucket"}, 1500)
	found := false
	for _, s := range p.Samples {
		if strings.HasSuffix(s.Metric, "_bucket") || math.IsNaN(s.Value) {
			t.Fatal(s)
		}
		if s.Metric == "go_goroutines" && s.Value == 84 {
			found = true
		}
	}
	if !found {
		t.Fatal(p)
	}
	p = ParsePrometheus("a{x=\"unterminated} 1\nb{=\"v\"} 2\nc{x=\"v\" 3\n", nil, nil, 10)
	if len(p.Samples) != 0 || p.ParseErrors != 3 {
		t.Fatal(p)
	}
	var body strings.Builder
	for i := 0; i < 600; i++ {
		fmt.Fprintf(&body, "m{i=\"%d\"} 1\n", i)
	}
	p = ParsePrometheus(body.String(), nil, nil, 500)
	if len(p.Samples) != 500 || !p.Capped {
		t.Fatal(len(p.Samples), p.Capped)
	}
	body.Reset()
	for i := 0; i < 40; i++ {
		for _, le := range []string{"0.1", "0.5", "1", "+Inf"} {
			fmt.Fprintf(&body, "http_request_duration_seconds_bucket{path=\"/p%d\",le=\"%s\"} 1\n", i, le)
		}
	}
	for i := 0; i < 40; i++ {
		fmt.Fprintf(&body, "http_request_duration_seconds_count{path=\"/p%d\"} 9\nhttp_request_duration_seconds_sum{path=\"/p%d\"} 1.5\n", i, i)
	}
	for i := 0; i < 40; i++ {
		fmt.Fprintf(&body, "http_requests_total{path=\"/p%d\",code=\"200\"} 5\n", i)
	}
	p = ParsePrometheus(body.String(), nil, nil, 100)
	counter, tier1, buckets := 0, 0, 0
	for _, s := range p.Samples {
		if s.Metric == "http_requests_total" {
			counter++
		} else if strings.HasSuffix(s.Metric, "_bucket") {
			buckets++
		} else {
			tier1++
		}
	}
	if !p.Capped || len(p.Samples) != 100 || counter != 40 || tier1 != 60 || buckets != 0 {
		t.Fatal(p.Capped, len(p.Samples), counter, tier1, buckets)
	}
	p = ParsePrometheus("m 1\n", nil, nil, 0)
	if !p.Capped || len(p.Samples) != 0 {
		t.Fatal(p)
	}
	p = ParsePrometheus("m{x=\"a\\tb\\n\",x=\"last\"} 1 arbitrary\nm 1 2 3\n", nil, nil, 10)
	if len(p.Samples) != 1 || p.Samples[0].Labels["x"] != "last" || p.ParseErrors != 1 {
		t.Fatal(p)
	}
}
func TestSourceJSONMappingsUnitsAndLabels(t *testing.T) {
	body := `{"build_info":{"version":"5.02.25","commit":"c0c4dce"},"go_routines_num":88,"memory_stats":{"sys":"27 MB"},"arr":[{"v":7}]}`
	p := ParseJSON(body, []Mapping{{Field: "memory_stats.sys", Metric: ptr("mem_sys_bytes"), Unit: BytesHuman}, {Field: "go_routines_num", Metric: ptr("goroutines"), Unit: Number}, {Field: "build_info.version", Label: ptr("version")}, {Field: "arr.0.v", Metric: ptr("arr_v"), Unit: Number}, {Field: "nope.x", Metric: ptr("x"), Unit: Number}})
	if len(p.Samples) != 3 || p.Samples[0].Value != 27*1024*1024 || p.Samples[1].Value != 88 || p.Samples[2].Value != 7 || p.Labels["version"] != "5.02.25" || p.ParseErrors != 1 {
		t.Fatal(p)
	}
	if ParseJSON("not json", nil).ParseErrors != 1 || ParseJSON(`{"x":"\ud800"}`, nil).ParseErrors != 1 || ParseJSON(`{"x":1e400}`, nil).ParseErrors != 1 {
		t.Fatal("strict Value parser")
	}
	p = ParseJSON(`{"x":null,"obj":{"z":"<tag>\u2028","a":1.0},"arr":[4]}`, []Mapping{{Field: "x", Label: ptr("nil")}, {Field: "obj", Label: ptr("object")}, {Field: "arr.+0", Metric: ptr("n"), Unit: Number}})
	if p.Labels["nil"] != "" || p.Labels["object"] != "{\"a\":1.0,\"z\":\"<tag>\u2028\"}" || len(p.Samples) != 1 || p.Samples[0].Value != 4 {
		t.Fatal(p)
	}
	p = ParseJSON(`{"x":1,"x":2}`, []Mapping{{Field: "x", Metric: ptr("x"), Unit: Number}})
	if len(p.Samples) != 1 || p.Samples[0].Value != 2 {
		t.Fatal(p)
	}
}
func TestSourceUnitsAndDuration(t *testing.T) {
	for _, tc := range []struct {
		value any
		unit  Unit
		want  *float64
	}{
		{"1.5 GiB", BytesHuman, ptr(1.5 * 1073741824)}, {"512Mi", BytesHuman, ptr(float64(512 * 1048576))}, {"2GB", BytesHuman, ptr(float64(2 * 1073741824))}, {"1024", BytesHuman, ptr(float64(1024))}, {json.Number("4096"), BytesHuman, ptr(float64(4096))}, {"3 parsecs", BytesHuman, nil},
		{"1m30s", DurationHuman, ptr(float64(90))}, {"250ms", DurationHuman, ptr(0.25)}, {"1h", DurationHuman, ptr(float64(3600))}, {"12", DurationHuman, ptr(float64(12))}, {"45%", Percent, ptr(float64(45))}, {true, Number, ptr(float64(1))}, {"x", Number, nil}, {nil, Number, nil}, {"45%%", Percent, ptr(float64(45))}, {true, Percent, nil}, {"-1h", DurationHuman, nil}, {"1 h2 m3 s", DurationHuman, ptr(float64(3723))}, {"250µs", DurationHuman, ptr(0.00025)}, {"1ms2", DurationHuman, nil}, {"1e3kb", BytesHuman, nil},
	} {
		got := ParseUnit(tc.value, tc.unit)
		if (got == nil) != (tc.want == nil) || got != nil && *got != *tc.want {
			t.Fatal(tc.value, tc.unit, got, tc.want)
		}
	}
	if got := ParseUnit("-NaN", Number); got == nil || !math.Signbit(*got) || !math.IsNaN(*got) {
		t.Fatal(got)
	}
}
func sample(metric string, labels map[string]string, value float64) Sample {
	return Sample{Metric: metric, Labels: labels, Value: value}
}
func TestSourceCollapseOrderRequestLabelsAndHealth(t *testing.T) {
	input := []Sample{sample("http_requests_total", map[string]string{"path": "/a", "method": "GET", "code": "200"}, 5), sample("http_requests_total", map[string]string{"path": "/b", "method": "POST", "code": "200"}, 7), sample("http_requests_total", map[string]string{"code": "500"}, 1), sample("http_request_duration_seconds_bucket", map[string]string{"path": "/a", "le": "0.1"}, 3), sample("http_request_duration_seconds_bucket", map[string]string{"path": "/b", "le": "0.1"}, 4), sample("up", nil, 1)}
	out := CollapseLabels(input)
	if len(out) != 4 || !reflect.DeepEqual(out[0].Labels, map[string]string{"code": "200"}) || out[0].Value != 12 || out[1].Labels["code"] != "500" || out[2].Labels["le"] != "0.1" || out[2].Value != 7 || out[3].Metric != "up" {
		t.Fatal(out)
	}
	out = CollapseLabelsWith([]Sample{sample("http_requests_total", map[string]string{"path": "/a", "method": "GET", "code": "200"}, 5), sample("http_requests_total", map[string]string{"path": "/a", "method": "GET", "code": "200"}, 2), sample("http_server_requests_seconds_count", map[string]string{"uri": "/b", "method": "POST", "status": "200"}, 7), input[3], input[4], sample("mem_sys_bytes", map[string]string{"path": "/x"}, 1)}, true)
	if len(out) != 4 || out[0].Labels["path"] != "/a" || out[0].Labels["method"] != "GET" || out[0].Value != 7 || out[1].Labels["path"] != "/b" || out[1].Labels["status"] != "200" || len(out[2].Labels) != 1 || out[2].Value != 7 || len(out[3].Labels) != 0 {
		t.Fatal(out)
	}
	out = CollapseLabelsWith([]Sample{sample("http_requests_total", map[string]string{"handler": "handler", "path": "path", "route": "route", "uri": "uri"}, 1)}, true)
	if out[0].Labels["path"] != "handler" {
		t.Fatal("source sorted first label wins", out)
	}
	for _, status := range []uint16{200, 299, 300, 503} {
		p := ParseHealth(status)
		want := 0.0
		if status >= 200 && status < 300 {
			want = 1
		}
		if len(p.Samples) != 2 || p.Samples[0].Value != want || p.Samples[1].Value != float64(status) {
			t.Fatal(p)
		}
	}
}

func TestSourceMonitorValueFloatSerializationIsNotJSONReparse(t *testing.T) {
	for _, tc := range []struct {
		v    float64
		want string
	}{{1, "1.0"}, {-0.0, "0.0"}, {1e15, "1000000000000000.0"}, {1e16, "1e+16"}, {1e-6, "1e-6"}} {
		if got := valueText(tc.v); got != tc.want {
			t.Errorf("%g =>%s want%s", tc.v, got, tc.want)
		}
	}
}
