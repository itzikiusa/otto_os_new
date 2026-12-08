package budget

import (
	"encoding/json"
	"math"
	"otto/internal/serdejson"
	"strconv"
	"strings"
	"testing"
)

func TestConfigDirectAndValueSemantics(t *testing.T) {
	for _, raw := range []string{`{}`, `[false,false,0,[],[]]`} {
		var c Config
		if e := json.Unmarshal([]byte(raw), &c); e != nil || c.Enforce || c.WindowDays != 0 {
			t.Fatal(raw, c, e)
		}
	}
	for _, raw := range []string{`{"enforce":true,"enforce":false}`, `{"workspaces":[{"workspace_id":"a"}]}`, `{"providers":[{"monthly_usd":1}]}`, `{"window_days":4294967296}`, `{"window_days":1.0}`, `{"workspaces":null}`, `{"enforce":null}`} {
		var c Config
		if e := json.Unmarshal([]byte(raw), &c); e == nil {
			t.Fatal("accepted", raw)
		}
	}
	raw := []byte(`{"enforce":true,"enforce":false,"ENFORCE":true,"window_days":4294967295}`)
	c, e := decodeStored(raw)
	if e != nil || c.Enforce || c.WindowDays != math.MaxUint32 {
		t.Fatal(c, e)
	}
	var direct Config
	raw = []byte(`{"future":"\ud800","workspaces":[["a",10]]}`)
	if e := json.Unmarshal(raw, &direct); e != nil || len(direct.Workspaces) != 1 || direct.Workspaces[0].MonthlyUSD != 10 {
		t.Fatal(direct, e)
	}
	if _, e := decodeStored(raw); e == nil {
		t.Fatal("persisted Value must validate unknown surrogate")
	}
	deep := `{"future":` + strings.Repeat(`[`, 160) + `0` + strings.Repeat(`]`, 160) + `}`
	if e := json.Unmarshal([]byte(deep), &direct); e != nil {
		t.Fatal(e)
	}
}
func TestConfigCanonicalSerializationAndBudgetWindow(t *testing.T) {
	raw, e := json.Marshal(Config{})
	if e != nil || string(raw) != `{"enforce":false,"block_on_exceed":false,"window_days":0,"workspaces":[],"providers":[]}` {
		t.Fatal(string(raw), e)
	}
	raw, e = json.Marshal(wsCap("a", 10, true))
	if e != nil || string(raw) != `{"enforce":true,"block_on_exceed":true,"window_days":0,"workspaces":[{"workspace_id":"a","monthly_usd":10.0}],"providers":[]}` {
		t.Fatal(string(raw), e)
	}
	for _, tc := range []struct{ in, want uint32 }{{0, 30}, {1, 1}, {3650, 3650}, {3651, 3650}, {math.MaxUint32, 3650}} {
		if got := BudgetWindow(Config{WindowDays: tc.in}); got != tc.want {
			t.Fatal(tc, got)
		}
	}
	raw, e = json.Marshal(Status{})
	if e != nil || !strings.Contains(string(raw), `"rows":[]`) {
		t.Fatal(string(raw), e)
	}
	raw, e = json.Marshal(Row{LimitUSD: math.Inf(1)})
	if e != nil || !strings.Contains(string(raw), `"label":null`) || !strings.Contains(string(raw), `"limit_usd":null`) {
		t.Fatal(string(raw), e)
	}
}
func TestConfigCanonicalFingerprintPreservesSourceStringEscaping(t *testing.T) {
	c := wsCap("<>&\u2028\u2029", 10, true)
	raw, e := c.CanonicalJSON()
	if e != nil || !strings.Contains(string(raw), "<>&\u2028\u2029") || strings.Contains(string(raw), `\u003c`) {
		t.Fatal(string(raw), e)
	}
}
func TestConfigF64MaterializationUsesSourceBitsOnce(t *testing.T) {
	raw := []byte(`{"workspaces":[{"workspace_id":"a","monthly_usd":8.016964310355091e-172}]}`)
	normalized, e := serdejson.NormalizeNumber("8.016964310355091e-172")
	if e != nil {
		t.Fatal(e)
	}
	want, e := strconv.ParseFloat(string(normalized), 64)
	if e != nil {
		t.Fatal(e)
	}
	var direct Config
	if e := json.Unmarshal(raw, &direct); e != nil {
		t.Fatal(e)
	}
	if got := direct.Workspaces[0].MonthlyUSD; math.Float64bits(got) != math.Float64bits(want) {
		t.Fatalf("direct got=%x want=%x", math.Float64bits(got), math.Float64bits(want))
	}
	stored, e := decodeStored(raw)
	if e != nil {
		t.Fatal(e)
	}
	if got := stored.Workspaces[0].MonthlyUSD; math.Float64bits(got) != math.Float64bits(want) {
		t.Fatalf("stored got=%x want=%x", math.Float64bits(got), math.Float64bits(want))
	}
}
