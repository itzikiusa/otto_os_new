package k8s

import (
	"encoding/json"
	"math"
	"sort"
	"strconv"
	"strings"

	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/rustfloat"
)

func trim(s string) string   { return strings.TrimSpace(s) }
func optional[T any](v T) *T { return &v }
func valueAt(v any, path string) (any, bool) {
	if path == "" {
		return v, true
	}
	if !strings.HasPrefix(path, "/") {
		return nil, false
	}
	for _, key := range strings.Split(path[1:], "/") {
		key = strings.ReplaceAll(strings.ReplaceAll(key, "~1", "/"), "~0", "~")
		switch x := v.(type) {
		case map[string]any:
			var ok bool
			v, ok = x[key]
			if !ok {
				return nil, false
			}
		case []any:
			if key == "" || len(key) > 1 && key[0] == '0' {
				return nil, false
			}
			index, e := strconv.ParseUint(key, 10, 64)
			if e != nil || index >= uint64(len(x)) {
				return nil, false
			}
			v = x[index]
		default:
			return nil, false
		}
	}
	return v, true
}
func strAt(v any, path string) string { x, _ := valueAt(v, path); s, _ := x.(string); return s }
func stringAt(v any, path string) *string {
	x, _ := valueAt(v, path)
	s, ok := x.(string)
	if !ok {
		return nil
	}
	return &s
}
func strDefault(v any, path, fallback string) string {
	if s := stringAt(v, path); s != nil {
		return *s
	}
	return fallback
}
func arrAt(v any, path string) []any { x, _ := valueAt(v, path); a, _ := x.([]any); return a }
func intAt(v any, path string) *int64 {
	x, _ := valueAt(v, path)
	switch n := x.(type) {
	case json.Number:
		if i, e := n.Int64(); e == nil {
			return &i
		}
		if f, e := n.Float64(); e == nil || math.IsInf(f, 0) {
			return optional(saturate(f))
		}
	case float64:
		return optional(saturate(n))
	case int64:
		return &n
	case int:
		return optional(int64(n))
	case uint64:
		if n <= math.MaxInt64 {
			return optional(int64(n))
		}
		return optional(saturate(float64(n)))
	}
	return nil
}
func intDefault(v any, path string, fallback int64) int64 {
	if p := intAt(v, path); p != nil {
		return *p
	}
	return fallback
}
func boolAt(v any, path string) bool { x, _ := valueAt(v, path); b, _ := x.(bool); return b }
func stringMap(v any) map[string]string {
	out := map[string]string{}
	for k, v := range object(v) {
		if s, ok := v.(string); ok {
			out[k] = s
		}
	}
	return out
}
func mapAt(v any, path string) map[string]any { x, _ := valueAt(v, path); return object(x) }
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
func timeAt(v any, path string) *chronotime.Time {
	s := stringAt(v, path)
	if s == nil {
		return nil
	}
	t, e := chronotime.ParseRFC3339(*s)
	if e != nil {
		return nil
	}
	return &t
}
func age(v any, path string, now chronotime.Time) int64 {
	if t := timeAt(v, path); t != nil {
		seconds := now.Sub(*t).NumSeconds()
		if seconds > 0 {
			return seconds
		}
	}
	return 0
}
func created(v any, path string) *int64 {
	if t := timeAt(v, path); t != nil {
		return optional(t.Unix())
	}
	return nil
}
func images(v any) []string {
	var out []string
	seen := map[string]bool{}
	for _, path := range []string{"/spec/containers", "/spec/template/spec/containers", "/spec/jobTemplate/spec/template/spec/containers"} {
		for _, c := range arrAt(v, path) {
			if image := stringAt(c, "/image"); image != nil && !seen[*image] {
				out = append(out, *image)
				seen[*image] = true
			}
		}
	}
	return out
}
func LabelSelector(item any) *string {
	labels := stringMap(mapAt(item, "/spec/selector/matchLabels"))
	if len(labels) == 0 {
		return nil
	}
	pairs := []string{}
	for _, k := range sortedKeys(labels) {
		pairs = append(pairs, k+"="+labels[k])
	}
	return optional(strings.Join(pairs, ","))
}
func saturate(f float64) int64 {
	if math.IsNaN(f) {
		return 0
	}
	if f >= float64(math.MaxInt64) {
		return math.MaxInt64
	}
	if f <= float64(math.MinInt64) {
		return math.MinInt64
	}
	return int64(f)
}
func splitQuantity(q string) (string, string) {
	end := 0
	for end < len(q) {
		c := q[end]
		numeric := c >= '0' && c <= '9' || c == '.' || c == '-' || c == '+'
		exponent := false
		if (c == 'e' || c == 'E') && end+1 < len(q) {
			exponent = true
			for _, b := range []byte(q[end+1:]) {
				if !(b >= '0' && b <= '9' || b == '-' || b == '+') {
					exponent = false
					break
				}
			}
		}
		if !numeric && !exponent {
			break
		}
		end++
	}
	return q[:end], q[end:]
}
func parseQuantity(q string, multipliers map[string]float64) *int64 {
	q = trim(q)
	if q == "" {
		return nil
	}
	num, suffix := splitQuantity(q)
	n, e := strconv.ParseFloat(num, 64)
	if e != nil && !math.IsInf(n, 0) {
		return nil
	}
	m, ok := multipliers[suffix]
	if !ok {
		return nil
	}
	return optional(saturate(math.Round(n * m)))
}
func ParseCPUMillicores(q string) *int64 {
	q = trim(q)
	if q == "" {
		return nil
	}
	num, suffix := splitQuantity(q)
	n, ok := rustfloat.Parse(num)
	if !ok {
		return nil
	}
	// Keep source arithmetic: reciprocal multiplication can cross a rounding
	// boundary (32499.999999999996u is 32 millicores, not 33).
	var millis float64
	switch suffix {
	case "":
		millis = n * 1000
	case "m":
		millis = n
	case "u":
		millis = n / 1000
	case "n":
		millis = n / 1000000
	case "k":
		millis = n * 1000000
	default:
		return nil
	}
	return optional(saturate(math.Round(millis)))
}
func ParseMemBytes(q string) *int64 {
	return parseQuantity(q, map[string]float64{"": 1, "Ki": 1024, "Mi": 1 << 20, "Gi": 1 << 30, "Ti": 1 << 40, "Pi": 1 << 50, "Ei": 1 << 60, "k": 1e3, "M": 1e6, "G": 1e9, "T": 1e12, "P": 1e15, "E": 1e18, "m": 1e-3})
}
func isDNSName(s string) bool {
	if s == "" || len(s) > 253 || !asciiAlnum(s[0]) || strings.Contains(s, "..") {
		return false
	}
	for i := range s {
		if !asciiAlnum(s[i]) && s[i] != '-' && s[i] != '.' {
			return false
		}
	}
	return true
}
func ValidateName(what, name string) error {
	if isDNSName(name) {
		return nil
	}
	return core.Error{Kind: core.Invalid, Detail: "invalid Kubernetes " + what + " name"}
}
func getOneArgs(kind Kind, ns *string, name string) ([]string, error) {
	if e := ValidateName("object", name); e != nil {
		return nil, e
	}
	args := []string{"get", kind.KubectlResource(), "-o", "json"}
	if kind.Namespaced() && ns != nil && trim(*ns) != "" {
		n := trim(*ns)
		if e := ValidateName("namespace", n); e != nil {
			return nil, e
		}
		args = append(args, "--namespace="+n)
	}
	return append(args, "--", name), nil
}
