package activityruntime

import (
	"crypto/sha256"
	"fmt"
	"otto/internal/orderedjson"
	"unicode/utf8"
)

const TrailDetailCap = 4 * 1024
const trailStringKeep = 1024

func trailHead(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
func clipDetailStrings(v any) any {
	switch x := v.(type) {
	case string:
		if len(x) > trailStringKeep {
			digest := sha256.Sum256([]byte(x))
			return fmt.Sprintf("%s… [%d bytes elided, sha256:%x]", trailHead(x, trailStringKeep), len(x), digest[:8])
		}
	case []any:
		for i, v := range x {
			x[i] = clipDetailStrings(v)
		}
	case *orderedjson.Object:
		x.Range(func(k string, v any) bool { x.Set(k, clipDetailStrings(v)); return true })
	}
	return v
}
func CapTrailDetail(v any) any {
	raw, _ := orderedjson.Marshal(v)
	if len(raw) <= TrailDetailCap {
		return v
	}
	v = clipDetailStrings(v)
	raw, _ = orderedjson.Marshal(v)
	if len(raw) <= TrailDetailCap {
		return v
	}
	out := orderedjson.New()
	out.Set("elided", true)
	out.Set("bytes", len(raw))
	out.Set("head", trailHead(string(raw), TrailDetailCap/2-64))
	return out
}
