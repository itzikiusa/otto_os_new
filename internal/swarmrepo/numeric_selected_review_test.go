package swarmrepo

import (
	"context"
	"encoding/json"
	"math"
	"otto/internal/serdejson"
	"strconv"
	"testing"
)

// Source get_agent returns a materialized Value; reserve_scheduled_run compares
// that same Value against one parse of the stored schedule. It never parses a
// serialization of the caller's already materialized schedule a second time.
func TestIndependentSwarmStoredScheduleRoundTripIsStillSeen(t *testing.T) {
	ctx := context.Background()
	seed := uint64(0x5edebad)
	var raw, once string
	for i := 0; i < 10000; i++ {
		seed ^= seed << 13
		seed ^= seed >> 7
		seed ^= seed << 17
		f := math.Float64frombits(seed)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			continue
		}
		input := strconv.FormatFloat(f, 'g', -1, 64)
		a, e := serdejson.NormalizeNumber(input)
		if e != nil {
			continue
		}
		b, e := serdejson.NormalizeNumber(string(a))
		if e != nil {
			continue
		}
		if string(a) != string(b) {
			raw = input
			once = string(a)
			break
		}
	}
	if raw == "" {
		t.Fatal("private source-number instability vector not found")
	}
	r := New(privateStore(t))
	s := activeSourceSwarm(t, r)
	original := json.RawMessage(`{"cadence":"interval","every_min":60,"enabled":true,"private_number":` + raw + `}`)
	a, e := r.CreateAgent(ctx, agentInput(s.ID, nil))
	sourceOK(t, e)
	_, e = r.exec(ctx, "private stored fixture", "UPDATE swarm_agents SET schedule_json=? WHERE id=?", string(original), a.ID)
	sourceOK(t, e)
	a, e = r.GetAgent(ctx, a.ID)
	sourceOK(t, e)
	if a.Schedule == nil {
		t.Fatal("missing schedule")
	}
	t.Logf("stored number %s; source once %s; selected schedule %s", raw, once, *a.Schedule)
	admitted, e := r.ReserveScheduledRun(ctx, scheduledInput(s.ID, a.ID), *a.Schedule, "2026-10-05T09:00:00+00:00")
	sourceOK(t, e)
	if admitted == nil {
		t.Fatal("unchanged selected schedule was rejected after repeated JSON number materialization")
	}
}
