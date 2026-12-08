package sharemanagement

import (
	"net/http/httptest"
	"testing"
)

func TestAuditFormDecoderPreservesMalformedPercentPairs(t *testing.T) {
	for _, v := range []struct{ raw, want string }{{"%+a", "% a"}, {"%2b", "+"}, {"%FF", "�"}, {"a+b", "a b"}, {"%;", "%;"}, {"%0x", "%0x"}} {
		if got := formValue(v.raw); got != v.want {
			t.Errorf("%q got%q want%q", v.raw, got, v.want)
		}
	}
}
func TestAuditQuerySourceOrderAndTypedChronoNumbers(t *testing.T) {
	for _, v := range []struct{ query, reason string }{{"limit=bad&limit=3", "limit: invalid digit found in string"}, {"limit=3&limit=bad", "duplicate field `limit`"}, {"offset=-9223372036854775809", "offset: number too small to fit in target type"}, {"from=bad", "from: input contains invalid characters"}} {
		w := httptest.NewRecorder()
		_, ok := auditQuery(w, httptest.NewRequest("GET", "/api/v1/audit-log?"+v.query, nil))
		if ok || w.Code != 400 || w.Body.String() != "Failed to deserialize query string: "+v.reason {
			t.Fatal(v, w.Code, w.Body.String())
		}
	}
	w := httptest.NewRecorder()
	q, ok := auditQuery(w, httptest.NewRequest("GET", "/api/v1/audit-log?from=2016-12-31T23:59:60Z&to=2026-01-01T01:00:00%2B01:00&limit=%2B1&unknown=%ff&action=%+a", nil))
	if !ok || q.From == nil || q.To == nil || q.Limit == nil || *q.Limit != 1 || q.Action == nil || *q.Action != "% a" {
		t.Fatal(q, w.Code, w.Body.String())
	}
}
