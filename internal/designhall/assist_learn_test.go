package designhall

import (
	"encoding/json"
	"fmt"
	"otto/internal/chronotime"
	"reflect"
	"strings"
	"testing"
	"time"
)

func designSignalFixture(id, art, kind, payload string, age int) DesignSignal {
	base, e := chronotime.ParseRFC3339("2026-10-24T10:00:00Z")
	if e != nil {
		panic(e)
	}
	at, e := base.CheckedAdd(chronotime.DeltaFromDuration(-time.Duration(age) * time.Minute))
	if e != nil {
		panic(e)
	}
	return DesignSignal{ID: id, WorkspaceID: "w1", ArtifactID: art, Kind: kind, ActorKind: "user", ActorID: "u1", Payload: json.RawMessage(payload), CreatedAt: at}
}
func findDesignRule(t *testing.T, rules []RuleCandidate, key string) RuleCandidate {
	t.Helper()
	for _, r := range rules {
		if r.Key == key {
			return r
		}
	}
	t.Fatal("missing rule", key, rules)
	return RuleCandidate{}
}
func TestDesignLearningSourceSlugsAndProperties(t *testing.T) {
	for _, tc := range []struct{ in, want string }{{"  Too Busy ", "too_busy"}, {"Off-brand!", "off-brand"}, {"???", ""}} {
		if got := DesignLearnSlug(tc.in); got != tc.want {
			t.Fatal(tc, got)
		}
	}
	for _, tc := range []struct{ in, want string }{{"objects[hero].material.color", "material.color"}, {"+pages[0].sections[faq]", "pages[].sections[]"}, {"title", "title"}} {
		if got := DesignLearnProperty(tc.in); got == nil || *got != tc.want {
			t.Fatal(tc, got)
		}
	}
	for _, in := range []string{"$", "-[x]"} {
		if got := DesignLearnProperty(in); got != nil {
			t.Fatal(in, got)
		}
	}
}
func TestDesignLearningSourceRepeatedChoicesBecomeReady(t *testing.T) {
	sigs := []DesignSignal{designSignalFixture("s1", "a1", "variant_accepted", `{"direction":"Bold"}`, 1), designSignalFixture("s2", "a2", "variant_accepted", `{"direction":"bold"}`, 2), designSignalFixture("s3", "a1", "variant_chosen", `{"direction":"bold"}`, 3), designSignalFixture("s4", "a3", "variant_rejected", `{"direction":"bold"}`, 4), designSignalFixture("s5", "a3", "variant_accepted", `{"direction":"calm"}`, 5)}
	c := ExtractDesignRules(sigs)
	bold := findDesignRule(t, c, "variant_direction:bold")
	if !bold.Ready || bold.SignalCount != 3 || bold.ArtifactCount != 2 || !reflect.DeepEqual(bold.SignalIDs, []string{"s1", "s2", "s3"}) || !strings.Contains(bold.Rationale, "rejected 1×") {
		t.Fatal(bold)
	}
	if findDesignRule(t, c, "variant_direction:calm").Ready || c[0].Key != "variant_direction:bold" || !reflect.DeepEqual(c, ExtractDesignRules(sigs)) {
		t.Fatal(c)
	}
}
func TestDesignLearningSourceOneArtifactOrLosingDirectionNotTeamRule(t *testing.T) {
	same := []DesignSignal{}
	for i := 0; i < 4; i++ {
		same = append(same, designSignalFixture(fmt.Sprint("s", i), "a1", "variant_accepted", `{"direction":"bold"}`, i))
	}
	if ExtractDesignRules(same)[0].Ready {
		t.Fatal(same)
	}
	losing := []DesignSignal{}
	for i := 0; i < 3; i++ {
		losing = append(losing, designSignalFixture(fmt.Sprint("w", i+1), fmt.Sprint("a", i+1), "variant_accepted", `{"direction":"bold"}`, i+1), designSignalFixture(fmt.Sprint("r", i), "a4", "variant_rejected", `{"direction":"bold"}`, 10+i))
	}
	if findDesignRule(t, ExtractDesignRules(losing), "variant_direction:bold").Ready {
		t.Fatal(losing)
	}
}
func TestDesignLearningSourceEditsRejectionsAndA11yAggregate(t *testing.T) {
	sigs := []DesignSignal{}
	for i, art := range []string{"a1", "a2", "a2"} {
		sigs = append(sigs, designSignalFixture(fmt.Sprint("e", i+1), art, "edit_after_draft", `{"format":"scene3d","summary":{"kind":"json","changed_paths":["objects[a].material.color","objects[b].material.color","lights[k].intensity"]}}`, 1))
	}
	for i, art := range []string{"a1", "a2", "a3"} {
		for _, v := range []struct{ prefix, kind, payload string }{{"r", "variant_rejected", `{"reason":"too busy"}`}, {"x", "variant_rejected", `{"reason":"other"}`}, {"y", "a11y_fix", `{"rule":"color-contrast","disposition":"accepted"}`}, {"z", "a11y_fix", `{"rule":"tap-target","disposition":"dismissed"}`}} {
			sigs = append(sigs, designSignalFixture(fmt.Sprint(v.prefix, i), art, v.kind, v.payload, 2))
		}
	}
	c := ExtractDesignRules(sigs)
	color := findDesignRule(t, c, "edit_property:scene3d:material.color")
	if color.SignalCount != 3 || !color.Ready || !strings.Contains(color.Rule, "scene3d") || !strings.Contains(color.Rule, "material.color") {
		t.Fatal(color)
	}
	if !findDesignRule(t, c, "reject_reason:too_busy").Ready || !findDesignRule(t, c, "a11y:color-contrast").Ready {
		t.Fatal(c)
	}
	for _, r := range c {
		if r.Key == "reject_reason:other" || r.Key == "a11y:tap-target" {
			t.Fatal(r)
		}
	}
}
