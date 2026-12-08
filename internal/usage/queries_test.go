package usage

import (
	"context"
	"io"
	"net/http"
	"otto/internal/chronotime"
	"otto/internal/usage/pricing"
	"otto/internal/usage/reportmodel"
	"strings"
	"sync"
	"testing"
)

func TestSourceBoundedSessionQueriesAndDailyRangeOffline(t *testing.T) {
	ctx := context.Background()
	e := &Engine{}
	if _, err := e.DailyModelRange(ctx, "2026-01-01", "2026-01-02"); err == nil {
		t.Fatal("offline ccusage read succeeded")
	}
	if rows, ok := e.SessionTotalsForIDs(ctx, nil); !ok || len(rows) != 0 {
		t.Fatal(rows, ok)
	}
	if _, ok := e.SessionTotalsForIDs(ctx, make([]string, 501)); ok {
		t.Fatal("accepted more than500")
	}
	var mu sync.Mutex
	var queries []string
	ch, _ := openFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		queries = append(queries, string(b))
		mu.Unlock()
		io.WriteString(w, reportSessionRow+"\n")
	}))
	e = &Engine{ch: ch}
	since, err := chronotime.ParseRFC3339("2026-10-23T09:12:13.456789Z")
	if err != nil {
		t.Fatal(err)
	}
	row := e.SessionTotalsFor(ctx, "id'\\x", &since)
	if row == nil || row.Events != 2 {
		t.Fatal(row)
	}
	rows, ok := e.SessionTotalsForIDs(ctx, []string{"a'", "b\\"})
	if !ok || len(rows) != 1 {
		t.Fatal(rows, ok)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(queries) != 2 || !strings.Contains(queries[0], "toDateTime64('2026-10-23 09:12:13.456', 3, 'UTC')") || !strings.Contains(queries[0], `session_id = 'id\'\\x'`) || !strings.Contains(queries[1], `session_id IN ('a\'','b\\')`) {
		t.Fatal(queries)
	}
}
func TestSourceForecastPricingFallbackAndQueryFailureBasis(t *testing.T) {
	e := &Engine{}
	est := uint64(5)
	out := e.Forecast(context.Background(), reportmodel.ForecastReq{Provider: "claude", Feature: "review", EstTokens: &est})
	want := pricing.EstimateCost("claude", 2, 2, 0, 0)
	if out.ProjectedCostUSD != want || out.Basis != "priced 5 estimated tokens (2 in / 2 out) at claude rates" {
		t.Fatal(out)
	}
	out = e.Forecast(context.Background(), reportmodel.ForecastReq{Provider: "claude"})
	if out.Basis != "usage engine not available" {
		t.Fatal(out)
	}
	ch, _ := openFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		q := string(b)
		if strings.Contains(q, "SELECT model") {
			io.WriteString(w, `{"model":"claude-haiku-4-5"}`+"\n")
			return
		}
		if !strings.Contains(q, `origin = 'a\'b'`) || !strings.Contains(q, "event_date >= today() - 29") {
			t.Error(q)
		}
		io.WriteString(w, `{"n":3,"mean_cost":0.1234567,"mean_tokens":20.5}`+"\n")
	}))
	e = &Engine{ch: ch}
	out = e.Forecast(context.Background(), reportmodel.ForecastReq{Provider: "claude", EstTokens: &est})
	if out.ProjectedCostUSD != pricing.EstimateCost("claude-haiku-4-5", 2, 2, 0, 0) {
		t.Fatal(out)
	}
	out = e.Forecast(context.Background(), reportmodel.ForecastReq{Provider: "claude", Feature: "a'b"})
	if out.ProjectedCostUSD != 0.123457 || !strings.Contains(out.Basis, `average of 3 a\'b/claude sessions`) {
		t.Fatal(out)
	}
}

func TestSourceProviderDailyAndAttributionQueries(t *testing.T) {
	var mu sync.Mutex
	var queries []string
	ch, _ := openFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		q := string(b)
		mu.Lock()
		queries = append(queries, q)
		mu.Unlock()
		switch {
		case strings.Contains(q, "AS key"):
			io.WriteString(w, `{"key":"story","cost":0.5,"tokens":4,"sessions":2}`+"\n")
		case strings.Contains(q, "GROUP BY provider"):
			io.WriteString(w, `{"provider":"p","events":2,"input_tokens":1,"output_tokens":1,"cache_read_tokens":1,"cache_write_tokens":1,"total_tokens":4,"cost_usd":0.5}`+"\n")
		default:
			io.WriteString(w, `{"day":"2026-10-23","events":2,"input_tokens":1,"output_tokens":1,"cache_read_tokens":1,"cache_write_tokens":1,"total_tokens":4,"cost_usd":0.5}`+"\n")
		}
	}))
	e := &Engine{ch: ch}
	providers, err := e.ProviderUsage(context.Background(), 0, true)
	if err != nil || len(providers) != 1 || providers[0].TotalTokens != 4 {
		t.Fatal(providers, err)
	}
	daily, err := e.DailyUsage(context.Background(), 2, false)
	if err != nil || len(daily) != 1 || daily[0].Day != "2026-10-23" {
		t.Fatal(daily, err)
	}
	attribution, err := e.Attribution(context.Background(), reportmodel.Story, 0)
	if err != nil || len(attribution) != 1 || attribution[0].CostUSD != 0.5 {
		t.Fatal(attribution, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(queries[0], "today() - 0 AND workspace_id != 'external'") || !strings.Contains(queries[1], "today() - 1") || !strings.Contains(queries[2], "story_id AS key") || !strings.Contains(queries[2], "AND story_id != ''") {
		t.Fatal(queries)
	}
}
