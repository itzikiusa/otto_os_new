package reportmodel

import (
	"math"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestSourceCHStringEscapesBackslashAndQuote(t *testing.T) {
	for _, c := range [][2]string{{"review", "review"}, {"o'brien", `o\'brien`}, {`x\`, `x\\`}, {`a\' OR 1=1 --`, `a\\\' OR 1=1 --`}} {
		if CHString(c[0]) != c[1] {
			t.Fatal(c, CHString(c[0]))
		}
	}
}
func TestSourceScopeNarrowsToListedSessions(t *testing.T) {
	if AllScope().Filter() != "" || AllScope().Label() != "all" || !AllScope().IsAll() {
		t.Fatal("all")
	}
	if SessionsScope(nil).Filter() != "AND 0" || SessionsScope(nil).Label() != "own" || SessionsScope(nil).IsAll() {
		t.Fatal("empty own")
	}
	ids := []string{"s1", "o'x"}
	scope := SessionsScope(ids)
	if scope.Filter() != `AND session_id IN ('s1','o\'x')` || scope.Label() != "own" {
		t.Fatal(scope.Filter())
	}
	ids[0] = "mutated"
	if scope.Filter() != `AND session_id IN ('s1','o\'x')` {
		t.Fatal("borrowed mutable slice escaped source immutable scope")
	}
}
func TestSourceSQLGroupsByModelAndExactTemplates(t *testing.T) {
	group := GroupedSQL("event_date >= today() - 6")
	if !strings.Contains(group, "GROUP BY event_date, provider, model") || !strings.Contains(group, "count() AS events") || !strings.Contains(DailyModelsSQL("1"), "GROUP BY event_date, provider, model") {
		t.Fatal(group)
	}
	for _, c := range []struct {
		file, got    string
		replacements []string
	}{{"grouped_sql", GroupedSQL("fixture"), []string{"{cond}", "fixture"}}, {"daily_models_sql", DailyModelsSQL("fixture"), []string{"{cond}", "fixture"}}, {"session_totals_sql", SessionTotalsSQL(7, true), []string{"{since}", "6", "{ws}", "AND workspace_id != 'external'"}}} {
		raw, e := os.ReadFile("testdata/" + c.file + ".sql")
		if e != nil {
			t.Fatal(e)
		}
		want := strings.NewReplacer(c.replacements...).Replace(string(raw))
		if c.got != want {
			t.Fatalf("source SQL %s\ngot %q\nwant %q", c.file, c.got, want)
		}
	}
	if Since(0) != 0 || Since(1) != 0 || Since(math.MaxUint32) != math.MaxUint32-1 || WorkspaceFilter(false) != "" || WorkspaceFilter(true) != "AND workspace_id != 'external'" {
		t.Fatal("window/filter")
	}
	if DefaultReportOptions() != (ReportOptions{SessionsLimit: 1000, DailyModels: true}) || ReportSessionLimit != 1000 {
		t.Fatal("report options")
	}
}
func TestSourceTopSessionsOrdersAndCaps(t *testing.T) {
	makeRow := func(id string, tokens, events uint64) SessionTotals {
		return SessionTotals{SessionID: id, TotalTokens: tokens, Events: events, Model: "m-" + id, LastActive: "2026-10-03 10:00:00.000"}
	}
	top := TopSessions([]SessionTotals{makeRow("a", 10, 1), makeRow("b", 30, 1), makeRow("c", 10, 5), makeRow("d", 1, 1)}, 3)
	ids := []string{}
	for _, row := range top {
		ids = append(ids, row.SessionID)
	}
	if !reflect.DeepEqual(ids, []string{"b", "c", "a"}) || top[0].Model != "m-b" || top[0].LastActive != "2026-10-03 10:00:00.000" {
		t.Fatal(top)
	}
}
func TestSourceSummaryReaggregatesSingleScan(t *testing.T) {
	row := func(day, p, m string, events, tokens uint64, cost float64) DayModelRow {
		return DayModelRow{Day: day, Provider: p, Model: m, Events: events, InputTokens: tokens, TotalTokens: tokens, CostUSD: cost}
	}
	p, d, m, dm := SummaryRollups([]DayModelRow{row("2026-10-01", "claude", "opus", 2, 100, .1), row("2026-10-01", "codex", "gpt", 1, 500, .0000004), row("2026-10-02", "claude", "opus", 3, 50, .2), row("2026-10-02", "claude", "sonnet", 1, 50, .05)})
	if len(p) != 2 || p[0].Provider != "codex" || p[0].Events != 1 || p[0].TotalTokens != 500 || p[1].Provider != "claude" || p[1].Events != 6 || p[1].TotalTokens != 200 || math.Abs(p[1].CostUSD-.35) >= 1e-9 || p[0].CostUSD != 0 {
		t.Fatal(p)
	}
	if len(d) != 2 || d[0].Day != "2026-10-01" || d[0].Events != 3 || d[0].TotalTokens != 600 || d[1].Day != "2026-10-02" || d[1].Events != 4 || d[1].TotalTokens != 100 {
		t.Fatal(d)
	}
	if len(m) != 3 || m[0].Model != "gpt" || m[0].Events != 1 || m[0].TotalTokens != 500 || m[1].Model != "opus" || m[1].Events != 5 || m[1].TotalTokens != 150 || m[2].Model != "sonnet" || m[2].Events != 1 || m[2].TotalTokens != 50 || len(dm) != 4 {
		t.Fatal(m, dm)
	}
}
func TestStableTiesKeepSourceOrder(t *testing.T) {
	p, _, m, dm := SummaryRollups([]DayModelRow{{Day: "z", Provider: "z", Model: "b", Events: 1, TotalTokens: 2}, {Day: "a", Provider: "a", Model: "z", Events: 1, TotalTokens: 2}, {Day: "b", Provider: "a", Model: "a", Events: 1, TotalTokens: 0}})
	if p[0].Provider != "a" || m[0].Provider != "a" || dm[0].Day != "z" {
		t.Fatal(p, m, dm)
	}
	top := TopSessions([]SessionTotals{{SessionID: "z", TotalTokens: 1}, {SessionID: "a", TotalTokens: 1}}, math.MaxUint)
	if top[0].SessionID != "z" || len(TopSessions(nil, 0)) != 0 {
		t.Fatal(top)
	}
}
