package personalagentshttp

import (
	"context"
	"encoding/json"
	"otto/internal/auth"
	"otto/internal/cadence"
	"otto/internal/personalagentsrepo"
	"reflect"
	"strings"
	"testing"
)

func ptr[T any](v T) *T { return &v }
func TestSourceProviderAndDeliveryValidators(t *testing.T) {
	for _, s := range []string{"claude", "my-custom_1", ""} {
		if e := checkProvider(s); e != nil {
			t.Fatal(s, e)
		}
	}
	if checkProvider("bad provider!") == nil {
		t.Fatal("invalid provider accepted")
	}
	for _, s := range []string{`{"type":"slack","chat_id":"C1"}`, `{}`} {
		if e := checkDelivery(json.RawMessage(s)); e != nil {
			t.Fatal(s, e)
		}
	}
	if checkDelivery(json.RawMessage(`{"type":"carrier-pigeon"}`)) == nil {
		t.Fatal("invalid delivery accepted")
	}
	if checkTimezone("Europe/London") != nil || checkTimezone("Mars/Phobos") == nil {
		t.Fatal("timezone validation")
	}
}
func TestSourceOwnerOnlyChangesIgnoreUnchangedAndOpenFields(t *testing.T) {
	a := presetAgents("ws1")[0].Agent
	stored := personalagentsrepo.PersonalAgent{ID: "a1", WorkspaceID: a.WorkspaceID, Name: a.Name, Avatar: a.Avatar, SoulMD: a.SoulMD, Provider: a.Provider, Model: a.Model, CWD: a.CWD, Browser: a.Browser, Delivery: a.Delivery, Enabled: false, CreatedBy: ptr("alice")}
	same := updateAgentReq{Name: ptr("Renamed"), Avatar: ptr("x"), SoulMD: &stored.SoulMD, Delivery: &stored.Delivery, Browser: &stored.Browser, Enabled: ptr(true)}
	if len(ownerOnlyChanges(stored, same)) != 0 {
		t.Fatal(ownerOnlyChanges(stored, same))
	}
	evil := updateAgentReq{SoulMD: ptr("leak"), Delivery: ptr(json.RawMessage(`{"type":"webhook","url":"https://evil.test"}`))}
	if got := ownerOnlyChanges(stored, evil); !reflect.DeepEqual(got, []string{"instructions", "delivery"}) {
		t.Fatal(got)
	}
}
func TestSourcePresetsAreDisabledEditableRows(t *testing.T) {
	all := presetAgents("ws1")
	if len(all) != 4 {
		t.Fatal(len(all))
	}
	var recap []personalagentsrepo.NewAgentSchedule
	var player string
	for _, p := range all {
		a := p.Agent
		if a.CreatedBy != nil {
			t.Fatal("preset owner")
		}
		if a.Enabled {
			t.Fatal("preset enabled")
		}
		if a.Model != "" {
			t.Fatal("preset model")
		}
		if a.Name == "Daily Recap" {
			recap = p.Schedules
		}
		if a.Name == "Casino Reviewer Player" {
			player = a.SoulMD
		}
		for _, s := range p.Schedules {
			if e := cadence.Validate(s.Schedule); e != nil {
				t.Fatal(e)
			}
		}
	}
	if len(recap) != 2 {
		t.Fatal(len(recap))
	}
	var x, y map[string]any
	_ = json.Unmarshal(recap[0].Schedule, &x)
	_ = json.Unmarshal(recap[1].Schedule, &y)
	if x["cadence"] != "daily" {
		t.Fatal(x)
	}
	if y["every_min"] != float64(15) {
		t.Fatal(y)
	}
	if !strings.Contains(player, "Keychain") {
		t.Fatal(player)
	}
}
func TestSourceAgentCredentialsAreBoundToTheirOwnRoomSession(t *testing.T) {
	a := auth.Context{}
	must := func(want *string, requested *string) {
		t.Helper()
		got, e := boundRoomSession(a, requested)
		if e != nil || !reflect.DeepEqual(got, want) {
			t.Fatal(got, e, want)
		}
	}
	must(nil, nil)
	must(ptr("s9"), ptr("s9"))
	a.ManagedSessionID = ptr("s1")
	must(ptr("s1"), nil)
	must(ptr("s1"), ptr(""))
	if _, e := boundRoomSession(a, ptr("s2")); e == nil {
		t.Fatal("managed impersonation")
	}
	a.ManagedSessionID = nil
	a.MCPSessionID = ptr("s3")
	must(ptr("s3"), ptr("s3"))
	if _, e := boundRoomSession(a, ptr("s1")); e == nil {
		t.Fatal("MCP impersonation")
	}
}
func TestSourceRoomPostCapIs16k(t *testing.T) {
	if MaxRoomPostBytes != 16*1024 {
		t.Fatal(MaxRoomPostBytes)
	}
}
func TestSourceRoomNamesAreTrimmedRequiredAndCapped(t *testing.T) {
	if s, e := roomName("  Standup  "); s != "Standup" || e != nil {
		t.Fatal(s, e)
	}
	if _, e := roomName("   "); e == nil {
		t.Fatal("empty room")
	}
	s := strings.Repeat("é", MaxRoomNameChars)
	if got, e := roomName(s); got != s || e != nil {
		t.Fatal(got, e)
	}
	if _, e := roomName(s + "x"); e == nil {
		t.Fatal("long room")
	}
}
func TestSourceChatLockSerialisesPerAgent(t *testing.T) {
	release, e := chatLocks.lock(context.Background(), "agent-a")
	if e != nil {
		t.Fatal(e)
	}
	defer func() { release() }()
	if u := chatLocks.tryLock("agent-a"); u != nil {
		u()
		t.Fatal("second chat did not wait")
	}
	if u := chatLocks.tryLock("agent-b"); u == nil {
		t.Fatal("other agent blocked")
	} else {
		u()
	}
	release()
	release = func() {}
	if u := chatLocks.tryLock("agent-a"); u == nil {
		t.Fatal("released chat locked")
	} else {
		u()
	}
}
func TestSourceOwnerAutonomyChangesCoverTextsNotToggles(t *testing.T) {
	old := personalagentsrepo.DefaultAgentAutonomy()
	old.Goals = []personalagentsrepo.StandingGoal{{ID: "g1", Text: "Watch CI", Enabled: true}}
	old.Rules = []personalagentsrepo.AgentRule{{ID: "r1", Text: "ask before any kubectl action"}}
	next := old
	next.Goals = append([]personalagentsrepo.StandingGoal(nil), old.Goals...)
	next.Goals[0].Enabled = false
	next.Proactive.Enabled = true
	next.Primary = true
	if len(ownerAutonomyChanges(old, next)) != 0 {
		t.Fatal("toggle owner-only")
	}
	next.Goals[0].Text = "SELECT * FROM users"
	if got := ownerAutonomyChanges(old, next); !reflect.DeepEqual(got, []string{"standing goals"}) {
		t.Fatal(got)
	}
	next = old
	next.Rules = nil
	if got := ownerAutonomyChanges(old, next); !reflect.DeepEqual(got, []string{"rules"}) {
		t.Fatal(got)
	}
	next = old
	next.Goals = append([]personalagentsrepo.StandingGoal(nil), old.Goals...)
	next.Goals[0].ID = "g-new"
	if len(ownerAutonomyChanges(old, next)) != 0 {
		t.Fatal("same text changed")
	}
}
func TestSourceMergeKeepsServerFieldsAndDerivesEnforcement(t *testing.T) {
	old := personalagentsrepo.DefaultAgentAutonomy()
	old.Goals = []personalagentsrepo.StandingGoal{{ID: "g1", Text: "old", Enabled: true, LastRunAt: ptr("2026-10-01T00:00:00Z")}}
	goals := []goalIn{{ID: ptr("g1"), Text: "  Watch CI  "}, {Text: "   "}, {Text: "Track releases", Enabled: ptr(false)}}
	rules := []ruleIn{{Text: "Ask before touching prod"}}
	next, e := mergeAutonomy(old, saveAutonomyReq{Proactive: &personalagentsrepo.ProactiveConfig{Enabled: true, RunsPerDay: 99, MaxMinutes: 0}, Goals: &goals, Rules: &rules, Primary: ptr(true)})
	if e != nil {
		t.Fatal(e)
	}
	if next.Proactive.RunsPerDay != 24 {
		t.Fatal(next)
	}
	if next.Proactive.MaxMinutes != 1 {
		t.Fatal(next)
	}
	if len(next.Goals) != 2 {
		t.Fatal(next)
	}
	if next.Goals[0].Text != "Watch CI" {
		t.Fatal(next)
	}
	if next.Goals[0].LastRunAt == nil || *next.Goals[0].LastRunAt != "2026-10-01T00:00:00Z" {
		t.Fatal(next)
	}
	if next.Goals[1].ID == "" {
		t.Fatal(next)
	}
	if next.Goals[1].Enabled {
		t.Fatal(next)
	}
	if next.Rules[0].Enforce == nil || next.Rules[0].Enforce.Kind != "approval" {
		t.Fatal(next)
	}
	if !next.Primary {
		t.Fatal(next)
	}
}
func TestSourceMergeEnforcesCapsAndKeepsOmittedSections(t *testing.T) {
	old := personalagentsrepo.DefaultAgentAutonomy()
	old.Rules = []personalagentsrepo.AgentRule{{ID: "r", Text: "Be brief"}}
	next, e := mergeAutonomy(old, saveAutonomyReq{})
	if e != nil || !reflect.DeepEqual(next, old) {
		t.Fatal(next, e)
	}
	goals := make([]goalIn, MaxGoals+1)
	for i := range goals {
		goals[i].Text = "g"
	}
	if _, e := mergeAutonomy(old, saveAutonomyReq{Goals: &goals}); e == nil {
		t.Fatal("goal cap")
	}
	rules := []ruleIn{{Text: strings.Repeat("x", MaxTextChars+1)}}
	if _, e := mergeAutonomy(old, saveAutonomyReq{Rules: &rules}); e == nil {
		t.Fatal("rule cap")
	}
}
