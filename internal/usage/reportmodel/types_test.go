package reportmodel

import (
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"

	"otto/internal/core"
)

func TestDTORequiredDefaultOptionalAndHiddenFields(t *testing.T) {
	var provider ProviderUsage
	if e := json.Unmarshal([]byte(`{"provider":"p","events":1,"input_tokens":2,"output_tokens":3,"total_tokens":5,"cost_usd":0.5}`), &provider); e != nil || provider.CacheReadTokens != 0 || provider.CacheWriteTokens != 0 {
		t.Fatal(provider, e)
	}
	if e := json.Unmarshal([]byte(`{"provider":"p"}`), &provider); e == nil {
		t.Fatal("Default derive must not default required serde fields")
	}
	var totals SessionTotals
	if e := json.Unmarshal([]byte(`{"session_id":"s","workspace_id":"w","provider":"p","events":1,"total_tokens":2,"cost_usd":0,"model":"m","last_active":"arbitrary source string"}`), &totals); e != nil || totals.Model != "m" || totals.LastActive != "arbitrary source string" {
		t.Fatal(totals, e)
	}
	raw, e := json.Marshal(totals)
	if e != nil || strings.Contains(string(raw), "model") || strings.Contains(string(raw), "last_active") {
		t.Fatal(string(raw), e)
	}
	var session SessionUsage
	if e := json.Unmarshal([]byte(`{"session_id":"s","workspace_id":"w","provider":"p","events":1,"total_tokens":2,"cost_usd":0,"last_active":"not a timestamp"}`), &session); e != nil || session.Title != nil || session.Kind != nil || session.WorkspaceName != nil || session.FallbackPriced {
		t.Fatal(session, e)
	}
	var forecast ForecastReq
	if e := json.Unmarshal([]byte(`{"feature":"review","provider":"claude"}`), &forecast); e != nil || forecast.EstTokens != nil {
		t.Fatal(forecast, e)
	}
	if e := json.Unmarshal([]byte(`{"feature":"review","provider":"claude","est_tokens":18446744073709551615}`), &forecast); e != nil || *forecast.EstTokens != math.MaxUint64 {
		t.Fatal(forecast, e)
	}
}
func TestSummaryAndReportVectorsAndScopeDefaults(t *testing.T) {
	var summary UsageSummary
	minimal := `{"days":0,"total_events":0,"total_input_tokens":0,"total_output_tokens":0,"total_tokens":0,"total_cost_usd":0,"providers":[],"daily":[],"sessions":[]}`
	if e := json.Unmarshal([]byte(minimal), &summary); e != nil || summary.Scope != "all" || summary.TotalCacheReadTokens != 0 || summary.TotalCacheWriteTokens != 0 {
		t.Fatal(summary, e)
	}
	if e := json.Unmarshal([]byte(strings.Replace(minimal, `"providers":[]`, `"providers":null`, 1)), &summary); e == nil {
		t.Fatal("null vector")
	}
	for _, v := range []any{UsageSummary{}, UsageReport{}} {
		raw, e := json.Marshal(v)
		if e != nil {
			t.Fatal(e)
		}
		if strings.Contains(string(raw), `:null`) {
			t.Fatal("source default Vec must serialize array", string(raw))
		}
	}
	var status UsageStatus
	if e := json.Unmarshal([]byte(`{"available":false,"enabled":true,"data_dir":"owned","retention_days":180,"metrics_interval_secs":60,"usage_rows":0,"metric_rows":0,"disk_bytes":0,"priced_as_of":"source"}`), &status); e != nil || status.Binary != nil || status.Version != nil || status.Tailer != nil {
		t.Fatal(status, e)
	}
	raw, e := json.Marshal(status)
	if e != nil || strings.Contains(string(raw), `"tailer"`) || !strings.Contains(string(raw), `"binary":null`) {
		t.Fatal(string(raw), e)
	}
}
func TestAttributionAliasEnumsAndFloatSemantics(t *testing.T) {
	for _, key := range []string{"cost", "cost_usd"} {
		var row AttributionRow
		if e := json.Unmarshal([]byte(`{"key":"x","`+key+`":1000000000000000.1,"tokens":1,"sessions":2}`), &row); e != nil || math.Float64bits(row.CostUSD) != 0x430c6bf526340000 {
			t.Fatal(row, e)
		}
		raw, e := json.Marshal(row)
		if e != nil || strings.Contains(string(raw), `"cost":`) {
			t.Fatal(string(raw), e)
		}
	}
	if _, e := DecodeJSON[AttributionRow]([]byte(`{"key":"x","cost":1,"cost_usd":`)); e == nil || !strings.Contains(e.Error(), "duplicate field `cost_usd`") {
		t.Fatal("alias duplicate precedence", e)
	}
	for _, name := range []string{"repo", "branch", "pr", "story", "swarm_task", "workflow", "channel", "review", "origin"} {
		d, ok := ParseAttributionDimension(name)
		if !ok || d.Column() == "" {
			t.Fatal(name, d)
		}
		var decoded AttributionDimension
		if e := json.Unmarshal([]byte(`{"`+name+`":null}`), &decoded); e != nil || decoded != d {
			t.Fatal(decoded, e)
		}
	}
	if _, ok := ParseAttributionDimension("Repo"); ok {
		t.Fatal("casefold")
	}
	var state TailerState
	if e := json.Unmarshal([]byte(`{"retrying":null}`), &state); e != nil || state != Retrying {
		t.Fatal(state, e)
	}
	raw, e := json.Marshal(ForecastResp{ProjectedCostUSD: math.NaN()})
	if e != nil || !strings.Contains(string(raw), `"projected_cost_usd":null`) {
		t.Fatal(string(raw), e)
	}
}

func TestRawJSONFloatVisitorRejectsContainerBeforeMalformedPayload(t *testing.T) {
	_, e := DecodeJSON[ProviderUsage]([]byte(`{"provider":"p","events":1,"input_tokens":2,"output_tokens":3,"total_tokens":5,"cost_usd":[`))
	if e == nil || !strings.Contains(e.Error(), "invalid type: sequence, expected f64") {
		t.Fatal(e)
	}
}
func TestSourceJSONU64AndTypedValueDecodingPreserveMaterializedBits(t *testing.T) {
	for _, c := range []struct {
		v  any
		n  uint64
		ok bool
	}{{json.Number("7"), 7, true}, {"12", 12, true}, {"+12", 12, true}, {nil, 0, false}, {json.Number("7.0"), 0, false}, {"-0", 0, false}, {" 12", 0, false}, {"18446744073709551615", math.MaxUint64, true}} {
		n, ok := JSONU64(c.v)
		if n != c.n || ok != c.ok {
			t.Fatal(c, n, ok)
		}
	}
	value := map[string]any{"provider": "p", "events": json.Number("1"), "input_tokens": json.Number("2"), "output_tokens": json.Number("3"), "total_tokens": json.Number("5"), "cost_usd": math.Float64frombits(0x430c6bf526340001)}
	row, e := DecodeValue[ProviderUsage](value)
	if e != nil || math.Float64bits(row.CostUSD) != 0x430c6bf526340001 {
		t.Fatal(row, e)
	}
	value["cost_usd"] = json.Number("1000000000000000.1")
	row, e = DecodeValue[ProviderUsage](value)
	if e != nil || math.Float64bits(row.CostUSD) != 0x430c6bf526340001 {
		t.Fatal("normalized Value was reparsed", row, e)
	}
	rows, e := DecodeRows[ProviderUsage]([]any{value, map[string]any{"events": json.Number("1")}})
	var domain core.Error
	if rows != nil || !errors.As(e, &domain) || domain.Kind != core.Internal || !strings.HasPrefix(domain.Detail, "decode usage row: ") {
		t.Fatal(rows, e)
	}
}

func TestAllRemainingReportDTOShapesAndEnumColumns(t *testing.T) {
	cases := []struct {
		name, raw string
		decode    func([]byte) (any, error)
	}{
		{"daily", `{"day":"arbitrary","events":1,"input_tokens":2,"output_tokens":3,"total_tokens":5,"cost_usd":0.25}`, func(b []byte) (any, error) { return DecodeJSON[DailyUsage](b) }},
		{"feature", `{"feature":"review","events":1,"input_tokens":2,"output_tokens":3,"total_tokens":5,"cost_usd":0.25}`, func(b []byte) (any, error) { return DecodeJSON[FeatureUsage](b) }},
		{"model", `{"provider":"p","model":"m","events":1,"input_tokens":2,"output_tokens":3,"total_tokens":5,"cost_usd":0.25}`, func(b []byte) (any, error) { return DecodeJSON[ModelUsage](b) }},
		{"monthly", `{"month":"arbitrary","events":1,"input_tokens":2,"output_tokens":3,"total_tokens":5,"cost_usd":0.25}`, func(b []byte) (any, error) { return DecodeJSON[MonthlyUsage](b) }},
		{"forecast", `{"projected_cost_usd":0.25,"basis":"source"}`, func(b []byte) (any, error) { return DecodeJSON[ForecastResp](b) }},
		{"tailer", `{"state":"stopped"}`, func(b []byte) (any, error) { return DecodeJSON[TailerStatus](b) }},
		{"report", `{"days":7,"generated_at":"arbitrary","priced_as_of":"source","scope":"own","otto_only":false,"totals":{"input_tokens":1,"output_tokens":2,"cache_read_tokens":0,"cache_write_tokens":0,"total_tokens":3,"cost_usd":0.25},"daily":[],"monthly":[],"models":[],"daily_models":[],"sessions":[]}`, func(b []byte) (any, error) { return DecodeJSON[UsageReport](b) }},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			v, e := test.decode([]byte(test.raw))
			if e != nil {
				t.Fatal(e)
			}
			raw, e := json.Marshal(v)
			if e != nil {
				t.Fatal(e)
			}
			if _, e = test.decode(raw); e != nil {
				t.Fatal(string(raw), e)
			}
		})
	}
	for _, test := range [][2]string{{"repo", "repo_id"}, {"branch", "branch"}, {"pr", "pr_number"}, {"story", "story_id"}, {"swarm_task", "swarm_task_id"}, {"workflow", "workflow_id"}, {"channel", "channel"}, {"review", "review_id"}, {"origin", "origin"}} {
		d, ok := ParseAttributionDimension(test[0])
		if !ok || d.Column() != test[1] {
			t.Fatal(test, d)
		}
	}
	for _, name := range []string{"running", "retrying", "stopped"} {
		var status TailerStatus
		if e := status.UnmarshalJSON([]byte(`{"state":"` + name + `","cause":null}`)); e != nil || string(status.State) != name || status.Cause != nil {
			t.Fatal(status, e)
		}
	}
	var group DayModelRow
	if e := group.UnmarshalJSON([]byte(`{"day":"d","provider":"p","model":"m","events":1,"input_tokens":2,"output_tokens":3,"cache_read_tokens":4,"cache_write_tokens":5,"total_tokens":14,"cost_usd":0.25}`)); e != nil || group.TotalTokens != 14 {
		t.Fatal(group, e)
	}
	if e := group.UnmarshalJSON([]byte(`{"day":"d","provider":"p","model":"m","events":1,"input_tokens":2,"output_tokens":3,"total_tokens":5,"cost_usd":0}`)); e == nil {
		t.Fatal("internal grouped scan requires cache columns")
	}
}

func TestOrderedValuePreservesSourceBadFieldAndAliasPrecedence(t *testing.T) {
	for _, test := range []struct {
		value OrderedObject
		want  string
	}{
		{OrderedObject{{Key: "events", Value: false}, {Key: "provider", Value: false}}, "invalid type: boolean `false`, expected u64"},
		{OrderedObject{{Key: "provider", Value: false}, {Key: "events", Value: false}}, "invalid type: boolean `false`, expected a string"},
	} {
		if _, e := DecodeValue[ProviderUsage](test.value); e == nil || e.Error() != test.want {
			t.Fatal(test, e)
		}
	}
	badFirst := OrderedObject{{Key: "key", Value: "x"}, {Key: "cost", Value: false}, {Key: "cost_usd", Value: json.Number("1")}}
	if _, e := DecodeValue[AttributionRow](badFirst); e == nil || e.Error() != "invalid type: boolean `false`, expected f64" {
		t.Fatal(e)
	}
	duplicateFirst := OrderedObject{{Key: "key", Value: "x"}, {Key: "cost", Value: json.Number("1")}, {Key: "cost_usd", Value: false}}
	if _, e := DecodeValue[AttributionRow](duplicateFirst); e == nil || e.Error() != "duplicate field `cost_usd`" {
		t.Fatal(e)
	}
	parent := OrderedObject{{Key: "days", Value: json.Number("7")}, {Key: "total_events", Value: json.Number("1")}, {Key: "total_input_tokens", Value: json.Number("1")}, {Key: "total_output_tokens", Value: json.Number("1")}, {Key: "total_tokens", Value: json.Number("2")}, {Key: "total_cost_usd", Value: json.Number("0")}, {Key: "providers", Value: []any{OrderedObject{{Key: "events", Value: false}, {Key: "provider", Value: false}}}}, {Key: "daily", Value: []any{}}, {Key: "sessions", Value: []any{}}}
	if _, e := DecodeValue[UsageSummary](parent); e == nil || e.Error() != "invalid type: boolean `false`, expected u64" {
		t.Fatal("nested ordering", e)
	}
}

func TestOrderedValueDuplicateKeysCollapseBeforeTypedVisit(t *testing.T) {
	entries := []ObjectEntry{{Key: "provider", Value: "p"}, {Key: "events", Value: false}, {Key: "events", Value: json.Number("1")}, {Key: "input_tokens", Value: json.Number("2")}, {Key: "output_tokens", Value: json.Number("3")}, {Key: "total_tokens", Value: json.Number("5")}, {Key: "cost_usd", Value: math.Float64frombits(0x430c6bf526340001)}}
	object := NewOrderedObject(entries)
	entries[0].Value = "mutated"
	if len(object) != 6 || object[1].Key != "events" || object[1].Value != json.Number("1") {
		t.Fatal(object)
	}
	row, e := DecodeValue[ProviderUsage](object)
	if e != nil || row.Provider != "p" || row.Events != 1 || math.Float64bits(row.CostUSD) != 0x430c6bf526340001 {
		t.Fatal(row, e)
	}
	// A caller may supply the literal form; it has the same Value semantics.
	entries[0].Value = "p"
	if row, e = DecodeValue[ProviderUsage](OrderedObject(entries)); e != nil || row.Events != 1 {
		t.Fatal(row, e)
	}
}
