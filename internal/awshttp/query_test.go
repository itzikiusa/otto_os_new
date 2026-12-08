package awshttp

import (
	"net/http/httptest"
	"testing"
)

func TestSourceFormQueryKeepsMalformedPercentAndLossyGroups(t *testing.T) {
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/aws?prefix=%ZZ%FF%FF&unknown=a&unknown=b", nil)
	q, ok := query(w, r, "prefix")
	if !ok || q.str("prefix") == nil || *q.str("prefix") != "%ZZ��" {
		t.Fatal(q, ok, w.Body.String())
	}
}
func TestSourceUnsignedQueryDiagnostics(t *testing.T) {
	for _, tc := range [][2]string{{"", "cannot parse integer from empty string"}, {"4294967296", "number too large to fit in target type"}, {"-1", "invalid digit found in string"}} {
		w := httptest.NewRecorder()
		q := queryValues{"max": tc[0]}
		if _, ok := q.u32(w, "max"); ok || w.Body.String() != "Failed to deserialize query string: max: "+tc[1] {
			t.Fatal(w.Body.String(), tc)
		}
	}
}

func TestSourceSignedQueryDiagnostics(t *testing.T) {
	for _, tc := range [][2]string{{"", "cannot parse integer from empty string"}, {"9223372036854775808", "number too large to fit in target type"}, {"-9223372036854775809", "number too small to fit in target type"}, {"x", "invalid digit found in string"}} {
		w := httptest.NewRecorder()
		q := queryValues{"start_time": tc[0]}
		if _, ok := q.i64(w, "start_time"); ok || w.Body.String() != "Failed to deserialize query string: start_time: "+tc[1] {
			t.Fatal(tc, w.Body.String())
		}
	}
}
