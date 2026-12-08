package monitor

import (
	"encoding/json"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"otto/internal/k8s"
	"otto/internal/rustfloat"
	"otto/internal/serdejson"
)

const SeriesCap = 1500

type Sample struct {
	Metric string
	Labels map[string]string
	Value  float64
}
type Parsed struct {
	Samples     []Sample
	Labels      map[string]string
	ParseErrors uint32
	Capped      bool
}

func emptyParsed() Parsed { return Parsed{Samples: []Sample{}, Labels: map[string]string{}} }
func selected(name string, include, exclude []string) bool {
	included := len(include) == 0
	for _, g := range include {
		if GlobMatch(g, name) {
			included = true
			break
		}
	}
	if !included {
		return false
	}
	for _, g := range exclude {
		if GlobMatch(g, name) {
			return false
		}
	}
	return true
}
func parseLabels(text string) (map[string]string, bool) {
	out := map[string]string{}
	chars := []rune(text)
	i := 0
	for {
		for i < len(chars) && (chars[i] == ' ' || chars[i] == ',') {
			i++
		}
		if i >= len(chars) {
			return out, true
		}
		start := i
		for i < len(chars) && chars[i] != '=' {
			i++
		}
		if i >= len(chars) {
			return nil, false
		}
		key := strings.TrimSpace(string(chars[start:i]))
		i++
		if i >= len(chars) || chars[i] != '"' {
			return nil, false
		}
		i++
		var value strings.Builder
		for {
			if i >= len(chars) {
				return nil, false
			}
			switch chars[i] {
			case '\\':
				i++
				if i >= len(chars) {
					return nil, false
				}
				if chars[i] == 'n' {
					value.WriteByte('\n')
				} else {
					value.WriteRune(chars[i])
				}
			case '"':
				goto closed
			default:
				value.WriteRune(chars[i])
			}
			i++
		}
	closed:
		i++
		if key == "" {
			return nil, false
		}
		out[key] = value.String()
	}
}
func ParsePrometheus(text string, include, exclude []string, cap int) Parsed {
	cap = max(0, cap)
	hardCap := math.MaxInt
	if cap <= math.MaxInt/6 {
		hardCap = cap * 6
	}
	p := parsePrometheusAll(text, include, exclude, hardCap)
	if len(p.Samples) > cap {
		p.Capped = true
		tier := func(name string) int {
			if strings.HasSuffix(name, "_bucket") {
				return 2
			}
			if strings.HasSuffix(name, "_count") || strings.HasSuffix(name, "_sum") {
				return 1
			}
			return 0
		}
		sort.SliceStable(p.Samples, func(i, j int) bool { return tier(p.Samples[i].Metric) < tier(p.Samples[j].Metric) })
		p.Samples = p.Samples[:cap]
	}
	return p
}
func parsePrometheusAll(text string, include, exclude []string, hardCap int) Parsed {
	p := emptyParsed()
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if len(p.Samples) >= hardCap {
			p.Capped = true
			break
		}
		at := strings.IndexFunc(line, func(c rune) bool { return c == '{' || unicode.IsSpace(c) })
		if at <= 0 {
			p.ParseErrors++
			continue
		}
		name, rest := line[:at], line[at:]
		labels := map[string]string{}
		tail := rest
		if body, ok := strings.CutPrefix(rest, "{"); ok {
			end := strings.IndexByte(body, '}')
			if end < 0 {
				p.ParseErrors++
				continue
			}
			var valid bool
			labels, valid = parseLabels(body[:end])
			if !valid {
				p.ParseErrors++
				continue
			}
			tail = body[end+1:]
		}
		parts := strings.Fields(tail)
		if len(parts) == 0 {
			p.ParseErrors++
			continue
		}
		value := parseRustFloat(parts[0])
		if value == nil || len(parts) > 2 {
			p.ParseErrors++
			continue
		}
		if !selected(name, include, exclude) || math.IsNaN(*value) || math.IsInf(*value, 0) {
			continue
		}
		p.Samples = append(p.Samples, Sample{Metric: name, Labels: labels, Value: *value})
	}
	return p
}

// Rust str::parse::<f64> uses decimal syntax, case-insensitive inf/infinity/NaN,
// and accepts overflow/underflow as infinity/zero. It does not admit Go's hex
// floats, underscores or whitespace. Frozen rustc 1.99 bit vectors live beside
// the tests, including the source's canonical signed quiet NaN payload.
func parseRustFloat(s string) *float64 {
	v, ok := rustfloat.Parse(s)
	if !ok {
		return nil
	}
	return &v
}
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}
func jsonPath(root any, path string) (any, bool) {
	cur := root
	for _, part := range strings.Split(path, ".") {
		switch value := cur.(type) {
		case map[string]any:
			var exists bool
			cur, exists = value[part]
			if !exists {
				return nil, false
			}
		case []any:
			part = strings.TrimPrefix(part, "+")
			index, e := strconv.ParseUint(part, 10, 64)
			if e != nil || index >= uint64(len(value)) {
				return nil, false
			}
			cur = value[index]
		default:
			return nil, false
		}
	}
	return cur, true
}
func decodeValue(raw []byte) (any, error) { return k8s.DecodeMonitorValue(raw) }

// serde_json::Value::to_string sorts object keys and escapes JSON controls,
// but leaves HTML and U+2028/U+2029 literal. net/json's encoder differs there.
func valueText(value any) string {
	var out strings.Builder
	var write func(any)
	writeString := func(s string) {
		out.WriteByte('"')
		for _, b := range []byte(s) {
			switch b {
			case '"':
				out.WriteString(`\"`)
			case '\\':
				out.WriteString(`\\`)
			case '\b':
				out.WriteString(`\b`)
			case '\f':
				out.WriteString(`\f`)
			case '\n':
				out.WriteString(`\n`)
			case '\r':
				out.WriteString(`\r`)
			case '\t':
				out.WriteString(`\t`)
			default:
				if b < 32 {
					out.WriteString(`\u00`)
					out.WriteByte("0123456789abcdef"[b>>4])
					out.WriteByte("0123456789abcdef"[b&15])
				} else {
					out.WriteByte(b)
				}
			}
		}
		out.WriteByte('"')
	}
	write = func(value any) {
		switch v := value.(type) {
		case nil:
			out.WriteString("null")
		case bool:
			out.WriteString(strconv.FormatBool(v))
		case string:
			writeString(v)
		case json.Number:
			out.WriteString(v.String())
		case float64:
			out.Write(serdejson.MarshalFloat64(v))
		case []any:
			out.WriteByte('[')
			for i, x := range v {
				if i > 0 {
					out.WriteByte(',')
				}
				write(x)
			}
			out.WriteByte(']')
		case map[string]any:
			out.WriteByte('{')
			keys := make([]string, 0, len(v))
			for k := range v {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for i, k := range keys {
				if i > 0 {
					out.WriteByte(',')
				}
				writeString(k)
				out.WriteByte(':')
				write(v[k])
			}
			out.WriteByte('}')
		}
	}
	write(value)
	return out.String()
}
func ParseJSON(body string, mappings []Mapping) Parsed {
	p := emptyParsed()
	root, err := decodeValue([]byte(body))
	if err != nil {
		p.ParseErrors++
		return p
	}
	for _, mapping := range mappings {
		value, exists := jsonPath(root, mapping.Field)
		if !exists {
			p.ParseErrors++
			continue
		}
		if mapping.Label != nil {
			label := ""
			if s, ok := value.(string); ok {
				label = s
			} else if value != nil {
				label = valueText(value)
			}
			p.Labels[*mapping.Label] = label
		}
		if mapping.Metric != nil {
			if number := ParseUnit(value, mapping.Unit); number != nil {
				p.Samples = append(p.Samples, Sample{Metric: *mapping.Metric, Labels: map[string]string{}, Value: *number})
			} else {
				p.ParseErrors++
			}
		}
	}
	return p
}

var KeepLabels = []string{"code", "status", "status_code", "le"}
var PathLabels = []string{"path", "handler", "route", "uri"}
var RequestCounters = []string{"http_requests_total", "http_server_requests_seconds_count"}
var LatencyBuckets = []string{"http_request_duration_seconds_bucket", "http_server_requests_seconds_bucket"}
var LatencySums = []string{"http_request_duration_seconds_sum", "http_server_requests_seconds_sum"}
var LatencyCounts = []string{"http_request_duration_seconds_count", "http_server_requests_seconds_count"}
var MemoryGauges = []string{"mem_working_set_bytes", "mem_sys_bytes", "jvm_memory_used_bytes"}

func contains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}
func IsCounter(metric string) bool {
	return strings.HasSuffix(metric, "_total") || strings.HasSuffix(metric, "_count") || strings.HasSuffix(metric, "_sum") || strings.HasSuffix(metric, "_bucket") || metric == "restarts_total"
}
func KeepsRequestLabels(metric string) bool {
	return IsCounter(metric) && !strings.HasSuffix(metric, "_bucket") && (contains(RequestCounters, metric) || contains(LatencySums, metric) || contains(LatencyCounts, metric))
}
func CollapseLabels(samples []Sample) []Sample { return CollapseLabelsWith(samples, false) }
func CollapseLabelsWith(samples []Sample, requestLabels bool) []Sample {
	index := map[string]int{}
	out := []Sample{}
	for _, s := range samples {
		keepRequest := requestLabels && KeepsRequestLabels(s.Metric)
		kept := map[string]string{}
		keys := make([]string, 0, len(s.Labels))
		for k := range s.Labels {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, key := range keys {
			value := s.Labels[key]
			if contains(KeepLabels, key) || keepRequest && key == "method" {
				kept[key] = value
			} else if keepRequest && contains(PathLabels, key) {
				if _, exists := kept["path"]; !exists {
					kept["path"] = value
				}
			}
		}
		keys = keys[:0]
		for k := range kept {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var composite strings.Builder
		appendKey := func(s string) {
			composite.WriteString(strconv.Itoa(len(s)))
			composite.WriteByte(':')
			composite.WriteString(s)
		}
		appendKey(s.Metric)
		for _, k := range keys {
			appendKey(k)
			appendKey(kept[k])
		}
		key := composite.String()
		if i, exists := index[key]; exists {
			out[i].Value += s.Value
		} else {
			index[key] = len(out)
			out = append(out, Sample{Metric: s.Metric, Labels: kept, Value: s.Value})
		}
	}
	return out
}
func ParseHealth(status uint16) Parsed {
	p := emptyParsed()
	up := 0.0
	if status >= 200 && status < 300 {
		up = 1
	}
	p.Samples = []Sample{{Metric: "up", Labels: map[string]string{}, Value: up}, {Metric: "http_status", Labels: map[string]string{}, Value: float64(status)}}
	return p
}
func numberValue(raw any) *float64 {
	var v float64
	switch n := raw.(type) {
	case json.Number:
		var e error
		v, e = n.Float64()
		if e != nil {
			return nil
		}
	case float64:
		v = n
	case float32:
		v = float64(n)
	case int:
		v = float64(n)
	case int64:
		v = float64(n)
	case uint64:
		v = float64(n)
	case uint32:
		v = float64(n)
	default:
		return nil
	}
	return &v
}
func splitNumSuffix(s string) (float64, string, bool) {
	t := strings.TrimSpace(s)
	end := len(t)
	for i, c := range t {
		if !(c >= '0' && c <= '9' || c == '.' || c == '-' || c == '+') {
			end = i
			break
		}
	}
	n := parseRustFloat(t[:end])
	if n == nil {
		return 0, "", false
	}
	return *n, asciiLower(strings.TrimSpace(t[end:])), true
}
func ParseUnit(raw any, unit Unit) *float64 {
	if number := numberValue(raw); number != nil {
		return number
	}
	switch unit {
	case Number, Bytes, "":
		if b, ok := raw.(bool); ok {
			n := 0.0
			if b {
				n = 1
			}
			return &n
		}
		if s, ok := raw.(string); ok {
			return parseRustFloat(strings.TrimSpace(s))
		}
	case Percent:
		if s, ok := raw.(string); ok {
			return parseRustFloat(strings.TrimSpace(strings.TrimRight(strings.TrimSpace(s), "%")))
		}
	case BytesHuman:
		if s, ok := raw.(string); ok {
			n, suffix, valid := splitNumSuffix(s)
			if !valid {
				return nil
			}
			mult := 1.0
			switch suffix {
			case "", "b":
			case "k", "kb", "ki", "kib":
				mult = 1024
			case "m", "mb", "mi", "mib":
				mult = 1024 * 1024
			case "g", "gb", "gi", "gib":
				mult = 1024 * 1024 * 1024
			case "t", "tb", "ti", "tib":
				mult = 1024 * 1024 * 1024 * 1024
			default:
				return nil
			}
			n *= mult
			return &n
		}
	case DurationHuman:
		if s, ok := raw.(string); ok {
			return ParseDurationSecs(s)
		}
	}
	return nil
}
func ParseDurationSecs(s string) *float64 {
	text := strings.TrimSpace(s)
	if n := parseRustFloat(text); n != nil {
		return n
	}
	total := 0.0
	num, unit := "", ""
	any := false
	flush := func() bool {
		if num == "" {
			return unit == ""
		}
		n := parseRustFloat(num)
		if n == nil {
			return false
		}
		mult := 0.0
		switch unit {
		case "h":
			mult = 3600
		case "m":
			mult = 60
		case "s":
			mult = 1
		case "ms":
			mult = .001
		case "us", "µs":
			mult = .000001
		case "ns":
			mult = .000000001
		default:
			return false
		}
		total += *n * mult
		num = ""
		unit = ""
		return true
	}
	for _, c := range text {
		if c >= '0' && c <= '9' || c == '.' {
			if unit != "" && !flush() {
				return nil
			}
			num += string(c)
			any = true
		} else if unicode.IsLetter(c) || c == 'µ' {
			unit += string(c)
		} else if !unicode.IsSpace(c) {
			return nil
		}
	}
	if !flush() || !any {
		return nil
	}
	return &total
}
