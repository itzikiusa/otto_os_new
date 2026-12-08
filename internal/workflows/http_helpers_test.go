package workflows

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSourceHTTPInputSanitationAndReviewMode(t *testing.T) {
	raw := json.RawMessage(`{"z":1,"origin_workspace_id":"other","origin_x":"x","channel":"slack","chat":"x","thread":"x","working_directory":"/r","callback_url":"x","repo_id":"r","base":"dev","pr":3,"repos":[],"a":2}`)
	manual, e := SanitizeInput(raw, false, nil)
	if e != nil || strings.Contains(string(manual), "origin_") || strings.Contains(string(manual), `"channel"`) || !strings.Contains(string(manual), `"working_directory"`) {
		t.Fatal(string(manual), e)
	}
	hook, e := SanitizeInput(raw, true, json.RawMessage(`{"working_directory":"/owned","result_channel":"slack","result_chat":"room","pr":4,"repos":[]}`))
	if e != nil || strings.Contains(string(hook), `"repo_id"`) || strings.Contains(string(hook), "callback_url") || !strings.Contains(string(hook), `"pr":4`) {
		t.Fatal(string(hook), e)
	}
	mode := " orchestrator "
	v, e := SeedReviewMode(nil, &mode)
	if e != nil || string(v) != `{"review_mode":"orchestrator"}` {
		t.Fatal(string(v), e)
	}
	for _, bad := range []string{`[]`, `"x"`, `false`} {
		mode = "fan_out"
		if _, e = SeedReviewMode(json.RawMessage(bad), &mode); e == nil {
			t.Fatal(bad)
		}
	}
}
func TestSourceTriggerSpecGuards(t *testing.T) {
	for _, c := range []struct{ kind, spec string }{{"webhook", `{"result_channel":"slack"}`}, {"event", `{"event_kind":"workflow_run_updated"}`}, {"event", `{"event_kind":"review_changed","filter_json":[]}`}, {"chat", `{"channel":"discord","chat":"room"}`}, {"schedule", `{"cadence":"monthly"}`}, {"webhook", `{"timezone":""}`}, {"webhook", `{"result_webhook":"file:///etc/passwd"}`}} {
		if e := ValidateTriggerSpec(c.kind, json.RawMessage(c.spec)); e == nil {
			t.Fatal(c)
		}
	}
	for _, kind := range FireableEventKinds {
		if e := ValidateTriggerSpec("event", json.RawMessage(`{"event_kind":"`+kind+`"}`)); e != nil {
			t.Fatal(kind, e)
		}
	}
}
