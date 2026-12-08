package archive

import (
	"encoding/json"
	"math"
	"otto/internal/orderedjson"
	"strings"
	"testing"
)

func TestArchiveCodecPreservesMaterializedFloatAndWideInteger(t *testing.T) {
	v := decode(`{"archive_format":2,"schema_version":196,"daemon_version":"fixture","snapshot_at":"fixture","records":{"fixture":[{"id":18446744073709551615,"n":1.0}]},"roots":[],"files":[],"excluded":[],"reconnect":[]}`).(*orderedjson.Object)
	records, _ := v.Get("records")
	rows, _ := records.(*orderedjson.Object).Get("fixture")
	materialized := math.Float64frombits(0x1cdb0f69b2ad243b)
	rows.([]any)[0].(*orderedjson.Object).Set("n", materialized)
	a, e := ParseArchiveValue(v)
	if e != nil {
		t.Fatal(e)
	}
	if math.Float64bits(a.Records["fixture"][0]["n"].(float64)) != math.Float64bits(materialized) || a.Records["fixture"][0]["id"] != json.Number("18446744073709551615") {
		t.Fatal("Value materialization changed")
	}
	b, e := a.MarshalJSON()
	if e != nil || !strings.Contains(string(b), "18446744073709551615") {
		t.Fatal(e)
	}
}
func TestArchiveCodecSourceStructShapeCaseAndDuplicateRules(t *testing.T) {
	base := `{"archive_format":2,"schema_version":196,"daemon_version":"fixture","snapshot_at":"fixture","records":{},"roots":[],"files":[],"excluded":[],"reconnect":[]}`
	if _, e := ParseArchiveJSON([]byte(base)); e != nil {
		t.Fatal(e)
	}
	for _, raw := range []string{strings.Replace(base, `"archive_format":2`, `"archive_format":-1`, 1), strings.Replace(base, `"records":{}`, `"records":[]`, 1), strings.Replace(base, `"roots":[]`, `"roots":[{"id":"r","kind":"data","owner_id":1}]`, 1), strings.Replace(base, `"archive_format":2`, `"Archive_Format":2`, 1), strings.Replace(base, `"archive_format":2`, `"archive_format":2,"archive_format":3`, 1)} {
		if _, e := ParseArchiveJSON([]byte(raw)); e == nil {
			t.Fatal("invalid archive accepted")
		}
	}
	if _, e := ParseArchiveJSON([]byte(`[2,196,"fixture","fixture",{},[],[],[],[]]`)); e != nil {
		t.Fatal("source positional struct rejected", e)
	}
}
