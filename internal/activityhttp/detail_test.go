package activityhttp

import (
	"fmt"
	"otto/internal/orderedjson"
	"strings"
	"testing"
	"unicode/utf8"
)

func activitySourcePredicate(t *testing.T, line int, ok bool) {
	t.Helper()
	if !ok {
		t.Fatalf("activity.rs:%d source predicate failed", line)
	}
}
func TestSourceTrailDetailIsCappedAtWrite(t *testing.T) {
	small := orderedjson.New()
	small.Set("command", "cargo build")
	got := capTrailDetail(small)
	a, _ := orderedjson.Marshal(got)
	b, _ := orderedjson.Marshal(small)
	activitySourcePredicate(t, 1051, string(a) == string(b))
	activitySourcePredicate(t, 1052, capTrailDetail(nil) == nil)
	big := orderedjson.New()
	big.Set("file_path", "/a.rs")
	big.Set("content", strings.Repeat("é", 50_000))
	w := capTrailDetail(big).(*orderedjson.Object)
	raw, _ := orderedjson.Marshal(w)
	activitySourcePredicate(t, 1056, len(raw) <= trailDetailCap)
	p, _ := w.Get("file_path")
	activitySourcePredicate(t, 1057, p == "/a.rs")
	c, _ := w.Get("content")
	activitySourcePredicate(t, 1059, strings.Contains(c.(string), "100000 bytes elided, sha256:"))
	if !utf8.ValidString(c.(string)) {
		t.Fatal("char boundary")
	}
	many := orderedjson.New()
	for i := 0; i < 50; i++ {
		many.Set(fmt.Sprintf("k%d", i), strings.Repeat("x", 900))
	}
	m := capTrailDetail(many).(*orderedjson.Object)
	elided, _ := m.Get("elided")
	activitySourcePredicate(t, 1070, elided == true)
	n, _ := m.Get("bytes")
	activitySourcePredicate(t, 1071, n.(int) > trailDetailCap)
	raw, _ = orderedjson.Marshal(m)
	activitySourcePredicate(t, 1072, len(raw) <= trailDetailCap)
}
