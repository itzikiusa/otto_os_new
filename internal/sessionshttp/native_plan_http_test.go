package sessionshttp

import (
	"encoding/json"
	"testing"
)

func TestNativePlanHTTPOptionalModePreservesDefaultAndPTYWire(t *testing.T) {
	f := setup(t)
	row := questionHTTPRow(t, f, false)
	path := "/api/v1/sessions/" + row.ID + "/control/turn"
	expect(t, f.call(t, "owner", "POST", path, `{"epoch":"1","text":"legacy native contract"}`), 409)
	for _, mode := range []string{"default", "plan"} {
		t.Run(mode, func(t *testing.T) {
			expect(t, f.call(t, "owner", "POST", path, `{"epoch":"1","text":"typed mode","mode":"`+mode+`"}`), 409)
		})
	}
	w := f.call(t, "owner", "GET", "/api/v1/sessions/"+row.ID+"/control", "")
	expect(t, w, 200)
	var snapshot struct {
		Capabilities map[string]json.RawMessage `json:"capabilities"`
	}
	if e := json.Unmarshal(w.Body.Bytes(), &snapshot); e != nil {
		t.Fatal(e)
	}
	if _, present := snapshot.Capabilities["plan_mode"]; present {
		t.Fatal("PTY wire gained a false optional Plan capability", w.Body.String())
	}
}
func TestNativePlanHTTPRejectsCallerModelAndUnrecognizedMode(t *testing.T) {
	f := setup(t)
	row := questionHTTPRow(t, f, false)
	path := "/api/v1/sessions/" + row.ID + "/control/turn"
	for _, body := range []string{`{"epoch":"1","text":"x","mode":""}`, `{"epoch":"1","text":"x","mode":"PLAN"}`, `{"epoch":"1","text":"x","mode":true}`, `{"epoch":"1","text":"x","mode":"plan","mode":"default"}`, `{"epoch":"1","text":"x","mode":"plan","model":"caller-model"}`, `{"epoch":"1","text":"x","mode":"plan","collaborationMode":{"mode":"plan","settings":{"model":"caller-model"}}}`} {
		t.Run(body, func(t *testing.T) { expect(t, f.call(t, "owner", "POST", path, body), 400) })
	}
}
