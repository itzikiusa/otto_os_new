package daemon

import (
	"context"
	"encoding/json"
	"otto/internal/state"
	"testing"
)

func TestAdminDBSourceUnitEnumMapTiming(t *testing.T) {
	t.Parallel()
	f, token, _ := workbenchActualFixture(t)
	db, e := adminDBPath(context.Background(), f.store)
	if e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		variant   string
		scheduled bool
	}{{"next_restart", true}, {"cancel", false}} {
		r := call(t, f.app.handler, "POST", "/api/v1/admin/db/compact", `{"confirm":true,"at":{"`+tc.variant+`":null}}`, token, nil)
		status(t, r, 200)
		var response map[string]json.RawMessage
		if e = json.Unmarshal(r.Body.Bytes(), &response); e != nil {
			t.Fatal(e)
		}
		var got bool
		if raw, ok := response["compaction_scheduled"]; !ok {
			t.Fatal("unit enum map incorrectly executed immediate compact", r.Body.String())
		} else if e = json.Unmarshal(raw, &got); e != nil || got != tc.scheduled {
			t.Fatal(r.Body.String(), e)
		}
		stats, e := state.MaintenanceStats(context.Background(), f.store)
		if e != nil || state.CompactionScheduled(db, stats) != tc.scheduled {
			t.Fatal("marker differs from source enum variant", e)
		}
	}
	r := call(t, f.app.handler, "POST", "/api/v1/admin/db/compact", `{"confirm":true,"at":{"now":null}}`, token, nil)
	status(t, r, 200)
	var report state.CompactReport
	if e = json.Unmarshal(r.Body.Bytes(), &report); e != nil || report.AutoVacuum != 2 {
		t.Fatal(report, e)
	}
}
