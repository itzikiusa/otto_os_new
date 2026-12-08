package telemetry

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"otto/internal/serdejson"
	"sort"
	"strconv"
	"strings"
	"time"
)

func uuid() string {
	var b [16]byte
	if _, e := rand.Read(b[:]); e != nil {
		panic("telemetry UUID entropy unavailable")
	}
	b[6] = b[6]&15 | 64
	b[8] = b[8]&63 | 128
	return hex.EncodeToString(b[:])
}
func NowNanos() uint64 {
	t := time.Now()
	if t.Unix() < 0 {
		return 0
	}
	return uint64(t.Unix())*1000000000 + uint64(t.Nanosecond())
}
func NowSeconds() int64 { return int64(NowNanos() / 1000000000) }
func NewSpanRecord(name, component string, durationMS float64) SpanRecord {
	now := NowNanos()
	nanos := durationMS * 1e6
	var duration uint64
	if !math.IsNaN(nanos) && nanos > 0 {
		if nanos >= float64(math.MaxUint64) {
			duration = math.MaxUint64
		} else {
			duration = uint64(nanos)
		}
	}
	return SpanRecord{TraceID: uuid(), SpanID: uuid()[:16], Name: name, Component: component, Kind: "internal", StartUnixNano: subSat(now, duration), DurationMS: durationMS, Status: "ok", Attributes: map[string]any{}}
}
func DecodeSpanRecord(raw []byte) (SpanRecord, error) {
	var v SpanRecord
	e := v.UnmarshalJSON(raw)
	return v, e
}
func (s SpanRecord) Validate() error { return s.ValidateAt(NowNanos()) }
func (s SpanRecord) ValidateAt(now uint64) error {
	if !ValidID(s.TraceID, 32) || !ValidID(s.SpanID, 16) || (s.ParentSpanID != nil && !ValidID(*s.ParentSpanID, 16)) {
		return errors.New("invalid trace/span ID")
	}
	if !SafeName(s.Name) || !SafeName(s.Component) || !oneOf(s.Kind, "client", "server", "internal", "producer", "consumer") || !oneOf(s.Status, "ok", "error", "unset", "cancelled") {
		return errors.New("invalid operation metadata")
	}
	if !finiteRange(s.DurationMS, 0, 3600000) {
		return errors.New("invalid span duration")
	}
	if s.StartUnixNano < subSat(now, 86400000000000) || s.StartUnixNano > addSat(now, 60000000000) {
		return errors.New("span timestamp outside ingestion window")
	}
	if len(s.Attributes) > 12 {
		return errors.New("too many attributes")
	}
	keys := make([]string, 0, len(s.Attributes))
	for key := range s.Attributes {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		value := s.Attributes[key]
		valid := false
		text, isString := value.(string)
		switch key {
		case "http.request.method":
			valid = isString && oneOf(text, "GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS")
		case "http.response.status_code":
			n, ok := asU64(value)
			valid = ok && n >= 100 && n <= 599
		case "http.route":
			valid = isString && safeRoute(text)
		case "otto.route":
			valid = isString && safeUIRoute(text)
		case "otto.lane":
			valid = isString && oneOf(text, "interactive", "background", "default", "foreground", "read", "write", "int", "bg", "long")
		case "otto.phase":
			valid = isString && oneOf(text, "queue", "request", "decode", "render", "import", "navigation", "work")
		case "otto.device":
			valid = isString && oneOf(text, "desktop", "phone", "tablet")
		case "otto.cpu.percent", "otto.rss.mb", "otto.items":
			n, ok := asFloat(value)
			valid = ok && finiteRange(n, 0, 1e9)
		}
		if !valid {
			return fmt.Errorf("attribute is not in the telemetry allowlist: %s", key)
		}
	}
	return nil
}
func ValidID(s string, n int) bool {
	if len(s) != n {
		return false
	}
	nonzero := false
	for _, c := range []byte(s) {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
		nonzero = nonzero || c != '0'
	}
	return nonzero
}
func SafeName(s string) bool {
	if len(s) == 0 || len(s) > 96 {
		return false
	}
	for _, c := range []byte(s) {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || strings.ContainsRune("._-", rune(c))) {
			return false
		}
	}
	return true
}
func safeRoute(s string) bool {
	if !strings.HasPrefix(s, "/") || len(s) > 192 {
		return false
	}
	for _, c := range []byte(s) {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("/_-{}:*", rune(c))) {
			return false
		}
	}
	return true
}

// UI labels use the narrower route grammar of the existing desktop producer.
func safeUIRoute(s string) bool {
	if len(s) < 2 || len(s) > 64 || s[0] != '/' {
		return false
	}
	segments := strings.Split(s[1:], "/")
	if len(segments) > 3 {
		return false
	}
	for _, segment := range segments {
		if len(segment) == 0 || len(segment) > 24 || segment[0] < 'a' || segment[0] > 'z' {
			return false
		}
		digits := 0
		allHex := true
		for i := range len(segment) {
			c := segment[i]
			switch {
			case c >= '0' && c <= '9':
				digits++
			case c >= 'a' && c <= 'f':
			case c >= 'g' && c <= 'z' || c == '-' || c == '_':
				allHex = false
			default:
				return false
			}
		}
		if digits > 4 || allHex && len(segment) >= 8 {
			return false
		}
	}
	return true
}

func oneOf(s string, values ...string) bool {
	for _, value := range values {
		if s == value {
			return true
		}
	}
	return false
}
func subSat(a, b uint64) uint64 {
	if a < b {
		return 0
	}
	return a - b
}
func addSat(a, b uint64) uint64 {
	if a > math.MaxUint64-b {
		return math.MaxUint64
	}
	return a + b
}
func asU64(v any) (uint64, bool) {
	switch x := v.(type) {
	case uint:
		return uint64(x), true
	case uint8:
		return uint64(x), true
	case uint16:
		return uint64(x), true
	case uint32:
		return uint64(x), true
	case uint64:
		return x, true
	case int:
		if x >= 0 {
			return uint64(x), true
		}
	case int8:
		if x >= 0 {
			return uint64(x), true
		}
	case int16:
		if x >= 0 {
			return uint64(x), true
		}
	case int32:
		if x >= 0 {
			return uint64(x), true
		}
	case int64:
		if x >= 0 {
			return uint64(x), true
		}
	case json.Number:
		n, e := serdejson.NormalizeNumber(x.String())
		if e != nil || strings.ContainsAny(n.String(), "-.eE") {
			return 0, false
		}
		u, e := strconv.ParseUint(n.String(), 10, 64)
		return u, e == nil
	}
	return 0, false
}
func asFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case float32:
		return float64(x), true
	case json.Number:
		n, e := serdejson.NormalizeNumber(x.String())
		if e != nil {
			return 0, false
		}
		f, e := strconv.ParseFloat(n.String(), 64)
		return f, e == nil
	case int:
		return float64(x), true
	case int8:
		return float64(x), true
	case int16:
		return float64(x), true
	case int32:
		return float64(x), true
	case int64:
		return float64(x), true
	case uint:
		return float64(x), true
	case uint8:
		return float64(x), true
	case uint16:
		return float64(x), true
	case uint32:
		return float64(x), true
	case uint64:
		return float64(x), true
	}
	return 0, false
}
