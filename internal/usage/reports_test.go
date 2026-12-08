package usage

import (
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/usage/reportmodel"
)

const reportGroupRow = `{"day":"2026-10-10","provider":"claude","model":"model-a","events":2,"input_tokens":10,"output_tokens":20,"cache_read_tokens":30,"cache_write_tokens":40,"total_tokens":100,"cost_usd":0.1234567}`
const reportSessionRow = `{"session_id":"s","workspace_id":"w","provider":"claude","model":"model-a","events":2,"input_tokens":10,"output_tokens":20,"cache_read_tokens":30,"cache_write_tokens":40,"total_tokens":100,"cost_usd":0.123457,"last_active":"2026-10-10 12:00:00"}`

func TestReportOfflineShapeAndRealBatchedQueries(t *testing.T) {
	ctx := context.Background()
	offline := &Engine{}
	summary, err := offline.SummaryScoped(ctx, 0, true, reportmodel.SessionsScope(nil))
	if err != nil || summary.Days != 0 || summary.Scope != "own" || summary.TotalTokens != 0 {
		t.Fatal(summary, err)
	}
	r, err := offline.Report(ctx, 0, true, reportmodel.AllScope())
	if err != nil || r.Scope != "all" || r.PricedAsOf != "2026-10-11" || !strings.HasSuffix(r.GeneratedAt, "+00:00") {
		t.Fatal(r, err)
	}
	var mu sync.Mutex
	queries := []string{}
	ch, _ := openFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		q := string(b)
		mu.Lock()
		queries = append(queries, q)
		mu.Unlock()
		if strings.Contains(q, "GROUP BY event_date, provider, model") {
			io.WriteString(w, reportGroupRow+"\n")
		} else {
			io.WriteString(w, reportSessionRow+"\n")
		}
	}))
	e := &Engine{ch: ch}
	r, err = e.ReportWith(ctx, 0, true, reportmodel.SessionsScope([]string{"s'\\id"}), reportmodel.ReportOptions{SessionsLimit: 0, DailyModels: false})
	if testNativeAdvancedReport {
		if err != nil || r.Totals.TotalTokens != 100 || r.Totals.CostUSD != 0.123457 || len(r.Sessions) != 1 || len(r.Monthly) != 1 || len(r.DailyModels) != 0 {
			t.Fatal(r, err)
		}
	} else if !errors.Is(err, ErrAdvancedReportUnavailable) {
		t.Fatal("populated report without a worker did not fail closed", r, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(queries) != 2 {
		t.Fatal(queries)
	}
	for _, q := range queries {
		if !strings.Contains(q, "event_date >= today() - 0") || !strings.Contains(q, "workspace_id != 'external'") || !strings.Contains(q, `session_id IN ('s\'\\id')`) {
			t.Fatal(q)
		}
		if strings.Contains(q, "GROUP BY session_id") && (!strings.Contains(q, "LIMIT 1") || !strings.Contains(q, "topK(1)(model)[1]")) {
			t.Fatal(q)
		}
	}
}
func TestSessionTotalsSingleFlightGenerationAndOwnedResult(t *testing.T) {
	var calls atomic.Int32
	ch, _ := openFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		time.Sleep(time.Millisecond * 10)
		io.WriteString(w, reportSessionRow+"\n")
	}))
	e := &Engine{ch: ch}
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rows, err := e.SessionTotals(context.Background(), 30, false)
			if err != nil || len(rows) != 1 || rows[0].TotalTokens != 100 {
				t.Error(rows, err)
			}
		}()
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatal("not singleflight", calls.Load())
	}
	rows, err := e.SessionTotals(context.Background(), 30, false)
	if err != nil {
		t.Fatal(err)
	}
	rows[0].TotalTokens = 0
	again, _ := e.SessionTotals(context.Background(), 30, false)
	if again[0].TotalTokens != 100 {
		t.Fatal("caller mutated shared cache")
	}
	e.counters.generation.Add(1)
	if _, err = e.SessionTotals(context.Background(), 30, false); err != nil || calls.Load() != 2 {
		t.Fatal(err, calls.Load())
	}
	if _, err = e.SessionTotals(context.Background(), 7, false); err != nil || calls.Load() != 3 {
		t.Fatal(err, calls.Load())
	}
}
func TestSummaryDropsMalformedGroupedRowsReportFailsAllOrNothing(t *testing.T) {
	var bad atomic.Bool
	bad.Store(true)
	ch, _ := openFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if strings.Contains(string(b), "GROUP BY event_date, provider, model") {
			io.WriteString(w, reportGroupRow+"\n")
			if bad.Load() {
				io.WriteString(w, `{"day":"bad"}`+"\n")
			}
		} else {
			io.WriteString(w, reportSessionRow+"\n")
		}
	}))
	e := &Engine{ch: ch}
	s, err := e.Summary(context.Background(), 30, false)
	if err != nil || s.TotalTokens != 100 || len(s.Sessions) != 1 {
		t.Fatal(s, err)
	}
	if _, err = e.Report(context.Background(), 30, false, reportmodel.AllScope()); err == nil {
		t.Fatal("report silently dropped malformed source row")
	}
	bad.Store(false)
	r, err := e.Report(context.Background(), 30, false, reportmodel.AllScope())
	if testNativeAdvancedReport {
		if err != nil || r.Totals.TotalTokens != 100 {
			t.Fatal(r, err)
		}
	} else if !errors.Is(err, ErrAdvancedReportUnavailable) {
		t.Fatal("well-formed rows still require a worker", r, err)
	}
}

func TestReportKeepsSourceMaterializedObjectErrorOrder(t *testing.T) {
	ch, _ := openFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if strings.Contains(string(b), "GROUP BY event_date, provider, model") {
			io.WriteString(w, `{"events":"bad first","day":false}`+"\n")
		} else {
			io.WriteString(w, reportSessionRow+"\n")
		}
	}))
	e := &Engine{ch: ch}
	_, err := e.Report(context.Background(), 1, false, reportmodel.AllScope())
	if err == nil || !strings.Contains(err.Error(), "expected u64") {
		t.Fatal("source Value insertion order lost", err)
	}
}

func TestSourceFeatureCostTotalOrderDistinguishesRoundedSignedZero(t *testing.T) {
	negative := strings.ReplaceAll(strings.ReplaceAll(reportSessionRow, `"session_id":"s"`, `"session_id":"negative"`), `"cost_usd":0.123457`, `"cost_usd":-0.0000001`)
	positive := strings.ReplaceAll(strings.ReplaceAll(reportSessionRow, `"session_id":"s"`, `"session_id":"positive"`), `"cost_usd":0.123457`, `"cost_usd":0.0000001`)
	ch, _ := openFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, negative+"\n"+positive+"\n") }))
	e := &Engine{ch: ch}
	// Exercise fresh source HashMap-equivalent bucket iteration; total_cmp must
	// order +0 before -0 regardless of the Go map's unspecified visitation.
	for i := 0; i < 256; i++ {
		rows, err := e.FeatureUsage(context.Background(), 1, false, func(row *SessionTotals) string { return row.SessionID })
		if err != nil || len(rows) != 2 || rows[0].Feature != "positive" || !math.Signbit(rows[1].CostUSD) {
			t.Fatal(rows, err)
		}
	}
}
