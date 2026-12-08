package uicommands

import "testing"

func TestAuditSourceUnitEnumMapCatalogRisk(t *testing.T) {
	_, rows, e := Parse(`{"version":1,"commands":[{"name":"audit","module":"shell","route":"/","risk":{"outward":null},"timeout_ms":1000,"description":"audit","input_schema":{}}]}`)
	if e != nil {
		t.Fatal(e)
	}
	if len(rows) != 1 || rows[0].Risk != Outward || !rows[0].Risk.Mutating() {
		t.Fatalf("source-valid outward map risk silently lost: %#v", rows)
	}
}

func TestAuditSourceUnitEnumMapCatalogOpaqueAndControls(t *testing.T) {
	prefix := `{"version":1,"commands":[{"name":"audit","module":"shell","route":"/","risk":`
	suffix := `,"timeout_ms":1000,"description":"audit","input_schema":{"risk":{"read":null},"N":18446744073709551615}}]}`
	for _, risk := range []string{`"outward"`, `{"outward":null}`} {
		_, rows, e := Parse(prefix + risk + suffix)
		if e != nil || len(rows) != 1 || rows[0].Risk != Outward {
			t.Fatal(e, rows)
		}
	}
	for _, risk := range []string{`null`, `{"outward":true}`, `{"unknown":null}`, `{"outward":null,"outward":null}`} {
		if _, _, e := Parse(prefix + risk + suffix); e == nil {
			t.Fatal("invalid catalog risk accepted", risk)
		}
	}
}
