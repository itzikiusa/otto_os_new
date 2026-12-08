package tailer

import (
	"encoding/json"
	"otto/internal/transcript"
	"reflect"
	"sort"
	"testing"
)

func usage(output uint64) transcript.ParsedUsage {
	return transcript.ParsedUsage{Model: "m", Input: 1, Output: output}
}
func cost(v float64) *float64 { return &v }
func roundtrip(t *testing.T, s *nativeState) *nativeState {
	t.Helper()
	b, e := json.Marshal(s)
	if e != nil {
		t.Fatal(e)
	}
	var out nativeState
	if e = json.Unmarshal(b, &out); e != nil {
		t.Fatal(e)
	}
	return &out
}
func TestSourceNativeCapEvictsOldestBaselinesAndAliases(t *testing.T) {
	var s nativeState
	if e := json.Unmarshal([]byte(`{"totals":{"legacy":{"usage":{"model":"m","input":1,"output":5,"cache_read":0,"cache_write":0},"cost_ticks":null}},"aliases":{"legacy-alias":"legacy"}}`), &s); e != nil {
		t.Fatal(e)
	}
	for i := 0; i < 10; i++ {
		k := "k" + string(rune('0'+i))
		a := "a" + string(rune('0'+i))
		if s.deltaAliased(k, []string{a}, usage(1), nil) == nil {
			t.Fatal(i)
		}
	}
	s.delta("k0", usage(2), nil)
	s.enforceCapAt(8)
	if len(s.totals) != 8 {
		t.Fatal(len(s.totals))
	}
	for _, gone := range []string{"legacy", "k1", "k2"} {
		if _, ok := s.totals[gone]; ok {
			t.Fatal(gone)
		}
	}
	if _, ok := s.totals["k0"]; !ok {
		t.Fatal("grown baseline not young")
	}
	if _, ok := s.aliases["legacy-alias"]; ok {
		t.Fatal("legacy alias retained")
	}
	if _, ok := s.aliases["a1"]; ok {
		t.Fatal("a1 retained")
	}
	if s.aliases["a3"] != "k3" {
		t.Fatal(s.aliases)
	}
	r := roundtrip(t, &s)
	r.delta("k3", usage(9), nil)
	r.enforceCapAt(6)
	if _, ok := r.totals["k3"]; !ok {
		t.Fatal("restored grown baseline lost")
	}
	if _, ok := r.totals["k4"]; ok {
		t.Fatal("restored oldest retained")
	}
}
func TestSourceDeletedGrokForgetsOnlyOwnTurns(t *testing.T) {
	s := newNativeState()
	for _, key := range []string{"grok:/s/a/updates.jsonl:t1", "grok:/s/a/updates.jsonl:t2", "grok:/s/ab/updates.jsonl:t1", "agy:c:step:1:f9"} {
		s.delta(key, usage(1), nil)
	}
	s.dirty = false
	s.forgetGrokFiles([]string{"/s/a/updates.jsonl"})
	left := []string{}
	for k := range s.totals {
		left = append(left, k)
	}
	sort.Strings(left)
	if !reflect.DeepEqual(left, []string{"agy:c:step:1:f9", "grok:/s/ab/updates.jsonl:t1"}) || !s.dirty {
		t.Fatal(left, s.dirty)
	}
}
func TestSourceLateResponseIdentityDoesNotRebillStep(t *testing.T) {
	s := newNativeState()
	u := transcript.ParsedUsage{Model: "m", Input: 100, Output: 10}
	source := "agy:c:step:1:f9"
	response := "agy:c:resp:new"
	if s.deltaAliased(source, []string{source}, u, cost(.1)) == nil {
		t.Fatal("missing first")
	}
	if s.deltaAliased(response, []string{source}, u, cost(.1)) != nil {
		t.Fatal("alias rebilled")
	}
	r := roundtrip(t, s)
	if r.deltaAliased(response, nil, u, cost(.1)) != nil {
		t.Fatal("restart rebilled")
	}
	u.Output = 20
	d := r.deltaAliased(response, []string{source}, u, cost(.2))
	if d == nil || d.usage.Input != 0 || d.usage.Output != 10 {
		t.Fatal(d)
	}
}
func TestSourceGenerationFirstStepLaterKeepsBaseline(t *testing.T) {
	s := newNativeState()
	u := transcript.ParsedUsage{Model: "m", Input: 100, Output: 10}
	generation, response, step := "agy:c:gen:0:f4", "agy:c:resp:r1", "agy:c:step:1:f9"
	if s.deltaAliased(generation, []string{response}, u, cost(.1)) == nil {
		t.Fatal("missing first")
	}
	s = roundtrip(t, s)
	if s.deltaAliased(step, []string{generation, response}, u, cost(.1)) != nil || !s.dirty {
		t.Fatal("new alias did not commit without new spend")
	}
	s = roundtrip(t, s)
	if s.deltaAliased(step, nil, u, cost(.1)) != nil {
		t.Fatal("alias restart rebilled")
	}
}
func TestSourceNativeReplayAndLateGrowthBillOnlyDifference(t *testing.T) {
	s := newNativeState()
	first := transcript.ParsedUsage{Model: "model", Input: 100, Output: 10, CacheRead: 50}
	d := s.delta("grok:turn:model", first, cost(.25))
	if d == nil || d.usage.Input != 100 || d.usage.Output != 10 || d.usage.CacheRead != 50 || d.cost == nil || *d.cost != .25 {
		t.Fatal(d)
	}
	if s.delta("grok:turn:model", first, cost(.25)) != nil {
		t.Fatal("replay rebilled")
	}
	r := roundtrip(t, s)
	if r.delta("grok:turn:model", first, cost(.25)) != nil {
		t.Fatal("restart rebilled")
	}
	final := first
	final.Output = 25
	d = r.delta("grok:turn:model", final, cost(.5))
	if d == nil || d.usage.Input != 0 || d.usage.Output != 15 || d.usage.CacheRead != 0 || d.cost == nil || *d.cost != .25 {
		t.Fatal(d)
	}
	if r.delta("grok:turn:model", first, cost(.25)) != nil {
		t.Fatal("older source reduced baseline")
	}
	d = r.delta("agy:conversation:1", first, nil)
	if d == nil || d.usage.Input != 100 {
		t.Fatal("independent sources merged", d)
	}
}
