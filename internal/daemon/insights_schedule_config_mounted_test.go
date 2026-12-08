//go:build !otto_insights_plugin_only

package daemon

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestMountedInsightsConfigPreservesSavedNoActivity(t *testing.T) {
	f := newInsightsHostFixture(t)
	dir := f.owner.service.Directory()
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"daily":true,"weekly":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	schedulePath := filepath.Join(dir, "schedule-state.json")
	schedule := `{
		"daily":{"period":"daily:20261022_20261022","attempts":1,"last_error":null,"gave_up":false,"no_activity":true,"at":"2026-10-23T08:01:00Z"},
		"weekly":{"period":"weekly:20261012_20261018","attempts":3,"last_error":"Report missing","gave_up":true,"at":"2026-10-19T08:01:00Z"}
	}`
	if err := os.WriteFile(schedulePath, []byte(schedule), 0600); err != nil {
		t.Fatal(err)
	}

	const configPath = "/api/v1/insights/config"
	checkConfig := func(dailyEnabled bool) {
		t.Helper()
		w := httptest.NewRecorder()
		f.h.ServeHTTP(w, f.base.request(http.MethodGet, configPath, ""))
		status(t, w, http.StatusOK)
		var config struct {
			Daily          bool `json:"daily"`
			Weekly         bool `json:"weekly"`
			ScheduleStatus map[string]struct {
				NoActivity *bool   `json:"no_activity"`
				LastError  *string `json:"last_error"`
				GaveUp     bool    `json:"gave_up"`
			} `json:"schedule_status"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &config); err != nil {
			t.Fatal(err)
		}
		daily, weekly := config.ScheduleStatus["daily"], config.ScheduleStatus["weekly"]
		if config.Daily != dailyEnabled || !config.Weekly {
			t.Fatalf("saved schedule toggles with daily=%v: %s", dailyEnabled, w.Body.String())
		}
		if daily.NoActivity == nil || !*daily.NoActivity || daily.LastError != nil || daily.GaveUp {
			t.Fatalf("saved no-activity attempt with daily=%v: %s", dailyEnabled, w.Body.String())
		}
		if weekly.NoActivity == nil || *weekly.NoActivity || weekly.LastError == nil || *weekly.LastError != "Report missing" || !weekly.GaveUp {
			t.Fatalf("saved legacy failure with daily=%v: %s", dailyEnabled, w.Body.String())
		}
	}
	checkConfig(true)
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, f.base.request(http.MethodPut, configPath, `{"daily":false,"weekly":true}`))
	status(t, w, http.StatusOK)
	checkConfig(false)

	saved, err := os.ReadFile(schedulePath)
	if err != nil || string(saved) != schedule {
		t.Fatalf("saved schedule state changed: %s, %v", saved, err)
	}
}
