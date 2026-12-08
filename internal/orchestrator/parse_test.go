package orchestrator

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"otto/internal/core"
	"strings"
	"testing"
)

func TestSourcePlanExtractionAndValidation(t *testing.T) {
	raw := `[{"action":"spawn_sessions","provider":"claude","count":2},{"action":"broadcast","text":"x"},{"action":"open_connection","connection_id":"c"},{"action":"run_command","session_id":"s","text":"y"}]`
	ctx := Context{Sessions: []SessionContext{{ID: "s"}}, Connections: []ConnectionContext{{ID: "c"}}}
	for _, body := range []string{raw, "prose " + raw + " done", "stray [1] [\"a\"] [] " + raw, "```JsOn\n" + raw + "\n```"} {
		plan, e := ParsePlan(body)
		if e != nil || len(plan) != 4 {
			t.Fatal(plan, e)
		}
		if e = ValidatePlan(plan, ctx, ctx.AllowedProviders()); e != nil {
			t.Fatal(e)
		}
	}
	for _, body := range []string{"no arrays", "[{oops}]", `[{"action":"bogus"}]`, `[[{"action":"broadcast","text":"nested must not be rescanned"}]]`} {
		if _, e := ParsePlan(body); e == nil {
			t.Fatal("accepted", body)
		}
	}
	got, e := ParsePlan(`[{"action":"broadcast","text":"prose"}]` + "```json\n" + `[{"action":"broadcast","text":"fence"}]` + "\n```")
	if e != nil || got[0].Text != "fence" {
		t.Fatal(got, e)
	}
	arr, ok := FindJSONArray(`x ["a]b",[1]] z [2]`)
	if !ok || arr != `["a]b",[1]]` {
		t.Fatal(arr, ok)
	}
	if _, e = ParsePlan("[1] []"); e == nil || !strings.Contains(e.Error(), "does not match schema") {
		t.Fatal(e)
	}
}
func TestSourcePlanReferenceAndBounds(t *testing.T) {
	ctx := Context{Sessions: []SessionContext{{ID: "s"}}, Connections: []ConnectionContext{{ID: "c"}}, AvailableProviders: []string{"custom"}}
	cases := []struct {
		plan   ActionPlan
		detail string
	}{{nil, "between 1 and 10"}, {ActionPlan{{Kind: SpawnSessions, Provider: "claude", Count: 1}}, "unknown provider"}, {ActionPlan{{Kind: SpawnSessions, Provider: "custom", Count: 0}}, ">= 1"}, {ActionPlan{{Kind: SpawnSessions, Provider: "custom", Count: 9}}, "<= 8"}, {ActionPlan{{Kind: Broadcast}}, "empty broadcast"}, {ActionPlan{{Kind: OpenConnection, ConnectionID: "other"}}, "unknown connection"}, {ActionPlan{{Kind: RunCommand, SessionID: "other"}}, "unknown session"}, {ActionPlan{{Kind: RunCommand, SessionID: "s"}}, "empty command"}}
	for _, tc := range cases {
		if e := ValidatePlan(tc.plan, ctx, ctx.AllowedProviders()); e == nil || !strings.Contains(e.Error(), tc.detail) {
			t.Fatalf("%+v: %v", tc, e)
		}
	}
	if e := ValidatePlan(ActionPlan{{Kind: SpawnSessions, Provider: "custom", Count: 8}, {Kind: Broadcast, Text: " "}, {Kind: RunCommand, SessionID: "s", Text: " "}}, ctx, ctx.AllowedProviders()); e != nil {
		t.Fatal(e)
	}
	if e := ValidatePlan(make(ActionPlan, 11), ctx, nil); e == nil {
		t.Fatal("overlong accepted")
	}
}
func TestSourcePlanTaggedWire(t *testing.T) {
	for _, raw := range []string{`{"action":"spawn_sessions","provider":"x","count":255}`, `{"count":1,"provider":"x","action":"spawn_sessions"}`, `{"action":"broadcast","text":"x","ignored":[true]}`, `{"action":"open_connection","connection_id":"c"}`, `{"action":"run_command","session_id":"s","text":"x"}`} {
		var a Action
		if e := json.Unmarshal([]byte(raw), &a); e != nil {
			t.Fatal(raw, e)
		}
		b, e := json.Marshal(a)
		if e != nil {
			t.Fatal(e)
		}
		var again Action
		if e = json.Unmarshal(b, &again); e != nil || again != a {
			t.Fatal(string(b), e)
		}
	}
	for _, raw := range []string{`null`, `[]`, `{"action":"broadcast"}`, `{"action":"broadcast","text":null}`, `{"action":"broadcast","text":3}`, `{"action":"broadcast","text":"x","text":"y"}`, `{"action":"broadcast","action":"broadcast","text":"x"}`, `{"action":"spawn_sessions","provider":"x","count":256}`, `{"action":"spawn_sessions","provider":"x","count":-1}`, `{"action":"spawn_sessions","provider":"x","count":1.0}`, `{"action":"broadcast","text":"x","ignored":"\ud800"}`} {
		var a Action
		if e := json.Unmarshal([]byte(raw), &a); e == nil {
			t.Fatal("accepted", raw)
		}
	}
}

func TestSourcePlanUsesPlainSchemaError(t *testing.T) {
	// Actual Rust plain ActionPlan oracle, extra0059, not a hand-authored error.
	file, e := os.Open("testdata/oracle-extra-output.jsonl")
	if e != nil {
		t.Fatal(e)
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	want := ""
	for scanner.Scan() {
		var v struct {
			ID     string
			Result struct{ Error string }
		}
		if e = json.Unmarshal(scanner.Bytes(), &v); e != nil {
			t.Fatal(e)
		}
		if v.ID == "orchestrator-extra-0059" {
			want = v.Result.Error
		}
	}
	if e = scanner.Err(); e != nil || want == "" {
		t.Fatal("missing actual oracle result", e)
	}
	_, e = ParsePlan(`[{"action":"bogus"}]`)
	var domain core.Error
	if !errors.As(e, &domain) || domain.Kind != core.Invalid || domain.Detail != "action plan does not match schema: "+want {
		t.Fatalf("source plain schema error mismatch: %v; expected %s", e, want)
	}
}
