package usage

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"otto/internal/usage/ccusage"
	"reflect"
	"testing"
	"time"
)

func TestCcusageCheckQueriesOursBeforeDiscoveryAndClampsLocalDates(t *testing.T) {
	found := 0
	run := 0
	now := time.Date(2026, 10, 23, 1, 2, 3, 0, time.FixedZone("fixture", -5*3600))
	options := CCUsageOptions{FindNPX: func() string { found++; return "private-fixture" }, Run: func(ctx context.Context, path string, args []string) (json.RawMessage, error) {
		run++
		if path != "private-fixture" || !reflect.DeepEqual(args, ccusage.Args("2026-10-23", "2026-10-23")) {
			t.Fatal(path, args)
		}
		return json.RawMessage(`{"daily":[]}`), nil
	}}
	e := &Engine{options: EngineOptions{Now: func() time.Time { return now }, CCUsage: &options}}
	out := e.CcusageCheck(context.Background(), 0)
	if out.Ran || out.Error == nil || found != 0 || run != 0 {
		t.Fatal(out, found, run)
	}
	ch, _ := openFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"day":"2026-10-23","provider":"claude","model":"model-a","input_tokens":1,"output_tokens":2,"cache_read_tokens":3,"cache_write_tokens":4,"total_tokens":10,"cost_usd":0.5}`+"\n")
	}))
	e.ch = ch
	out = e.CcusageCheck(context.Background(), 0)
	if !out.Ran || out.Error != nil || found != 1 || run != 1 || out.Since != "2026-10-23" || out.Until != "2026-10-23" || out.TotalsOurs.TotalTokens != 10 {
		t.Fatal(out, found, run)
	}
}
