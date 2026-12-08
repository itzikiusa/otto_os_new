package personalagentsrepo

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestSourceDTORequiredDefaultNullAndHiddenFields(t *testing.T) {
	schedule := `{"id":"s","agent_id":"a","schedule":null,"timezone":"UTC","directive":"d","enabled":true,"created_at":"not-a-date","updated_at":"u"}`
	var s PersonalAgentSchedule
	if e := json.Unmarshal([]byte(schedule), &s); e != nil || s.Permission != "directed" || s.ArmedAt != nil || s.LastRunAt != nil || s.ScheduleGeneration != 0 || string(s.Schedule) != "null" {
		t.Fatal(s, e)
	}
	run := `{"id":"r","agent_id":"a","workspace_id":"w","status":"running","trigger":"x","started_at":"string-not-date","summary":"","delivered":false,"attempts":1,"skipped_delivery":false,"created_at":"c","proactive_stamp":{"admitted":"untrusted"}}`
	var r PersonalAgentRun
	if e := json.Unmarshal([]byte(run), &r); e != nil || r.Mode != "directed" || r.GoalID != nil || r.ProactiveStamp != nil || r.ReadOnly {
		t.Fatal(r, e)
	}
	for _, raw := range []string{`{}`, `{"id":"s"}`, bytesToString(bytes.ReplaceAll([]byte(schedule), []byte(`"enabled":true`), []byte(`"enabled":null`))), bytesToString(bytes.ReplaceAll([]byte(schedule), []byte(`"directive":"d"`), []byte(`"directive":"\ud800"`))), bytesToString(bytes.ReplaceAll([]byte(schedule), []byte(`"enabled":true`), []byte(`"enabled":true,"permission":null`)))} {
		var v PersonalAgentSchedule
		if json.Unmarshal([]byte(raw), &v) == nil {
			t.Fatal("source typed schedule accepted", raw)
		}
	}
	var a PersonalAgent
	if json.Unmarshal([]byte(`{}`), &a) == nil {
		t.Fatal("required agent fields")
	}
	var room AgentRoom
	if json.Unmarshal([]byte(`{}`), &room) == nil {
		t.Fatal("required room fields")
	}
	var m AgentRoomMessage
	if json.Unmarshal([]byte(`{}`), &m) == nil {
		t.Fatal("required message fields")
	}
	var activity RoomActivity
	if json.Unmarshal([]byte(`{}`), &activity) == nil {
		t.Fatal("derive Default does not imply serde defaults")
	}
	var cfg AgentAutonomy
	if e := json.Unmarshal([]byte(`{"goals":[["g","watch"]],"rules":[["r","rule",["deny",["prod"]]]]}`), &cfg); e != nil || !cfg.Goals[0].Enabled || cfg.Rules[0].Enforce.Kind != "deny" {
		t.Fatal(cfg, e)
	}
}
func bytesToString(v []byte) string { return string(v) }
