package insights

import (
	"encoding/json"
	"os"
	"otto/internal/chronotime"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func put(t *testing.T, p, s string) {
	t.Helper()
	if e := os.MkdirAll(filepath.Dir(p), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(p, []byte(s), 0600); e != nil {
		t.Fatal(e)
	}
}
func TestSourceConfigRoundTripsAndDefaultsOff(t *testing.T) {
	d := t.TempDir()
	c := ReadConfig(d)
	if c.Daily || c.Weekly || c.Monthly {
		t.Fatal(c)
	}
	on := Config{Daily: true, Monthly: true}
	if e := WriteConfig(d, on); e != nil {
		t.Fatal(e)
	}
	c = ReadConfig(d)
	if c != on || !c.Enabled(Day) || c.Enabled(Week) || !c.Enabled(Month) {
		t.Fatal(c)
	}
}
func TestSourceConcurrentConfigSavesNeverTear(t *testing.T) {
	d := t.TempDir()
	a := filepath.Join(d, "config.json")
	if uniqueTemp(a) == uniqueTemp(a) {
		t.Fatal("shared temp")
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				if e := WriteConfig(d, Config{Daily: true, Provider: "p" + strings.Repeat("x", 4096)}); e != nil {
					t.Error(e)
				}
			}
		}(i)
	}
	wg.Wait()
	c := ReadConfig(d)
	if !c.Daily || !strings.HasPrefix(c.Provider, "p") {
		t.Fatal(c)
	}
	rows, _ := os.ReadDir(d)
	for _, r := range rows {
		if strings.HasSuffix(r.Name(), ".tmp") {
			t.Fatal(r.Name())
		}
	}
}
func TestSourceScheduledFailuresAreRecordedAndCleared(t *testing.T) {
	d := t.TempDir()
	if len(ReadScheduleStatus(d)) != 0 {
		t.Fatal("not empty")
	}
	msg := "the run ended without writing a report"
	failed := ScheduleAttempt{Period: "daily:20261022_20261022", Attempts: 3, LastError: &msg, GaveUp: true, At: chronotime.Now()}
	writeScheduleStatus(d, "daily", &failed)
	weekly := failed
	weekly.Attempts = 1
	weekly.GaveUp = false
	writeScheduleStatus(d, "weekly", &weekly)
	all := ReadScheduleStatus(d)
	if !reflect.DeepEqual(all["daily"], failed) || len(all) != 2 {
		t.Fatal(all)
	}
	b, err := json.Marshal(ConfigView{Config: Config{Daily: true}, ScheduleStatus: all})
	if err != nil {
		t.Fatal(err)
	}
	var view map[string]any
	if err := json.Unmarshal(b, &view); err != nil {
		t.Fatal(err)
	}
	if view["daily"] != true || view["schedule_status"].(map[string]any)["daily"].(map[string]any)["gave_up"] != true {
		t.Fatal(string(b))
	}
	writeScheduleStatus(d, "daily", nil)
	all = ReadScheduleStatus(d)
	if _, ok := all["daily"]; ok || len(all) != 1 {
		t.Fatal(all)
	}
}
func TestSourceCatchUpCapSurvivesRestartsAndHonoursStop(t *testing.T) {
	d := t.TempDir()
	key := "weekly:20260610_20260616"
	base, stem, ok := artifactStem(d, key)
	if !ok {
		t.Fatal("stem")
	}
	path := filepath.Join(base, "completion-"+stem+".json")
	if !catchUpAllowed(d, key) {
		t.Fatal("no manifest")
	}
	put(t, path, `{"run_id":"s1","complete":false,"attempt":2}`)
	if !catchUpAllowed(d, key) {
		t.Fatal("premature cap")
	}
	put(t, path, `{"run_id":"s1","complete":false,"attempt":3}`)
	if catchUpAllowed(d, key) {
		t.Fatal("not capped")
	}
	put(t, path, `{"run_id":"s1","complete":false,"attempt":1}`)
	if e := markStopped(path, "other"); e != nil || !catchUpAllowed(d, key) {
		t.Fatal(e)
	}
	if e := markStopped(path, "s1"); e != nil || catchUpAllowed(d, key) {
		t.Fatal(e)
	}
	m := completionManifest(path)
	if nextAttempt(m, false) != 2 || nextAttempt(m, true) != 0 || nextAttempt(nil, false) != 1 {
		t.Fatal(m)
	}
}
func TestSourceRecoveryPeriodDoneRequiresIndexAndHTMLNotCollectionArtifacts(t *testing.T) {
	d := t.TempDir()
	a, b := date(2026, 6, 10), date(2026, 6, 16)
	put(t, filepath.Join(d, "weekly/metrics-weekly-20260610_20260616.json"), "{}")
	if PeriodDone(d, Week, a, b) {
		t.Fatal("metrics alone")
	}
	put(t, filepath.Join(d, "index.json"), `{"series":[{"period_key":"weekly:20260610_20260616"}]}`)
	if PeriodDone(d, Week, a, b) {
		t.Fatal("index+metrics")
	}
	put(t, filepath.Join(d, "weekly/report-weekly-20260610_20260616.html"), "<html>complete</html>")
	if !PeriodDone(d, Week, a, b) {
		t.Fatal("legacy committed")
	}
	os.Remove(filepath.Join(d, "index.json"))
	if PeriodDone(d, Week, a, b) {
		t.Fatal("HTML without index")
	}
}
func TestSourceRecoveryHTMLPublicationIsNotFinalAgentCompletion(t *testing.T) {
	d := t.TempDir()
	key := "weekly:20260610_20260616"
	run := ActiveRun{RunID: "test-session", ReportKey: key}
	put(t, filepath.Join(d, "weekly/report-weekly-20260610_20260616.html"), "report")
	put(t, filepath.Join(d, "index.json"), `{"series":[{"period_key":"weekly:20260610_20260616"}]}`)
	if runCompleted(d, run) {
		t.Fatal("owes summary ledger")
	}
	put(t, filepath.Join(d, "weekly/summary-weekly-20260610_20260616.md"), "Actions")
	put(t, filepath.Join(d, "weekly/completion-weekly-20260610_20260616.json"), `{"run_id":"test-session","complete":true}`)
	if runCompleted(d, run) {
		t.Fatal("owes metrics")
	}
	put(t, filepath.Join(d, "weekly/metrics-weekly-20260610_20260616.json"), "{}")
	if !runCompleted(d, run) {
		t.Fatal("complete missing")
	}
	run.RunID = "replacement-session"
	if runCompleted(d, run) {
		t.Fatal("completed replacement")
	}
}
func TestSourceRecoveryPendingManifestKeepsInterruptedPeriodDue(t *testing.T) {
	d := t.TempDir()
	put(t, filepath.Join(d, "weekly/report-weekly-20260610_20260616.html"), "report")
	put(t, filepath.Join(d, "index.json"), `{"series":[{"period_key":"weekly:20260610_20260616"}]}`)
	put(t, filepath.Join(d, "weekly/completion-weekly-20260610_20260616.json"), `{"run_id":"interrupted","complete":false}`)
	if PeriodDone(d, Week, date(2026, 6, 10), date(2026, 6, 16)) {
		t.Fatal("interrupted done")
	}
}
func TestSourceListReportsParsesAndSortsNewestFirst(t *testing.T) {
	d := t.TempDir()
	put(t, filepath.Join(d, "weekly/report-weekly-20260601_20260607.html"), "<html>")
	put(t, filepath.Join(d, "weekly/summary-weekly-20260601_20260607.md"), "line1\nline2")
	put(t, filepath.Join(d, "weekly/metrics-weekly-20260608_20260614.json"), "{}")
	r := ListReports(d)
	if len(r) != 2 {
		t.Fatal(r)
	}
	if r[0].PeriodStart != "2026-06-08" || r[0].PeriodEnd != "2026-06-14" || r[0].HTMLPath != nil || r[1].PeriodStart != "2026-06-01" || r[1].Kind != "weekly" || r[1].HTMLPath == nil || r[1].Summary != "line1\nline2" {
		t.Fatal(r)
	}
}
func TestSourceParsePeriodFromFilenameAcceptsAllThreePrefixes(t *testing.T) {
	for _, tc := range []struct{ name, word, a, b string }{{"report-daily-20260617_20260617.html", "daily", "20260617", "20260617"}, {"summary-monthly-20260501_20260531.md", "monthly", "20260501", "20260531"}, {"metrics-weekly-20260608_20260614.json", "weekly", "20260608", "20260614"}} {
		a, b, ok := parsePeriodFromFilename(tc.name, tc.word)
		if !ok || a != tc.a || b != tc.b {
			t.Fatal(tc)
		}
	}
	for _, s := range []string{"report-daily-20260617_20260617.html", "index.json"} {
		if _, _, ok := parsePeriodFromFilename(s, "weekly"); ok {
			t.Fatal(s)
		}
	}
}
func TestConfigSourceTypedDefaultsNotCaseFolded(t *testing.T) {
	d := t.TempDir()
	for _, s := range []string{`{"daily":null}`, `{"daily":true,"daily":false}`, `{"provider":3}`, `true`, `[]`} {
		put(t, filepath.Join(d, "config.json"), s)
		if c := ReadConfig(d); c != (Config{}) {
			t.Fatal(s, c)
		}
	}
	put(t, filepath.Join(d, "config.json"), `{"Daily":true,"future":"\ud800"}`)
	if c := ReadConfig(d); c != (Config{}) {
		t.Fatal(c)
	}
}
