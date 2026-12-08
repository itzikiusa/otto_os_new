package swarmrepo

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"testing"
)

func ptr[T any](v T) *T { return &v }
func swarmInput() NewSwarm {
	return NewSwarm{WorkspaceID: "ws", Name: "test", Description: "", Config: json.RawMessage(`{}`), CreatedBy: "u"}
}
func projectInput(swarm string, story *string) NewProject {
	return NewProject{SwarmID: swarm, WorkspaceID: "ws", Name: "project", Description: "", StoryID: story, CreatedBy: "u"}
}
func agentInput(swarm string, schedule *json.RawMessage) NewAgent {
	return NewAgent{SwarmID: swarm, WorkspaceID: "ws", Name: "agent", Title: "title", Provider: "claude", Skills: json.RawMessage(`[]`), Schedule: schedule, CreatedBy: "u"}
}
func TestSourceSwarmBudgetColumnsRoundtrip(t *testing.T) {
	r := New(privateStore(t))
	ctx := context.Background()
	s, e := r.CreateSwarm(ctx, swarmInput())
	if e != nil {
		t.Fatal(e)
	}
	if s.MaxAttempts != 3 || s.MaxTotalRuns != nil || s.MaxCostUSD != nil || s.MaxRuntimeSecs != nil || s.RunStartedAt != nil || s.PauseReason != nil {
		t.Fatal(s)
	}
	s, e = r.UpdateSwarm(ctx, s.ID, SwarmPatch{MaxTotalRuns: ptr(ptr(int64(5))), MaxCostUSD: ptr(ptr(2.5)), MaxRuntimeSecs: ptr(ptr(int64(600))), MaxAttempts: ptr(int64(2))})
	if e != nil || s.MaxTotalRuns == nil || *s.MaxTotalRuns != 5 || s.MaxCostUSD == nil || *s.MaxCostUSD != 2.5 || s.MaxRuntimeSecs == nil || *s.MaxRuntimeSecs != 600 || s.MaxAttempts != 2 {
		t.Fatal(s, e)
	}
	s, e = r.UpdateSwarm(ctx, s.ID, SwarmPatch{MaxCostUSD: ptr[*float64](nil)})
	if e != nil || s.MaxCostUSD != nil || s.MaxTotalRuns == nil || *s.MaxTotalRuns != 5 {
		t.Fatal(s, e)
	}
}
func TestSourceSwarmStatusRuntimeAnchorAndPauseReason(t *testing.T) {
	r := New(privateStore(t))
	ctx := context.Background()
	s, e := r.CreateSwarm(ctx, swarmInput())
	if e != nil {
		t.Fatal(e)
	}
	if e = r.SetSwarmStatus(ctx, s.ID, "active"); e != nil {
		t.Fatal(e)
	}
	s, e = r.GetSwarm(ctx, s.ID)
	if e != nil || s.Status != "active" || s.RunStartedAt == nil || s.PauseReason != nil {
		t.Fatal(s, e)
	}
	if e = r.PauseSwarmWithReason(ctx, s.ID, "cost budget reached"); e != nil {
		t.Fatal(e)
	}
	s, e = r.GetSwarm(ctx, s.ID)
	if e != nil || s.Status != "paused" || s.PauseReason == nil || *s.PauseReason != "cost budget reached" || s.RunStartedAt != nil {
		t.Fatal(s, e)
	}
	if e = r.SetSwarmStatus(ctx, s.ID, "active"); e != nil {
		t.Fatal(e)
	}
	s, e = r.GetSwarm(ctx, s.ID)
	if e != nil || s.PauseReason != nil || s.RunStartedAt == nil {
		t.Fatal(s, e)
	}
}
func TestSourceSwarmProjectStoryConflictAndFirstWriter(t *testing.T) {
	r := New(privateStore(t))
	ctx := context.Background()
	a, b := "a", "b"
	winner, e := r.CreateProject(ctx, projectInput("swarm", &a))
	if e != nil {
		t.Fatal(e)
	}
	loser, e := r.CreateProject(ctx, projectInput("swarm", nil))
	if e != nil {
		t.Fatal(e)
	}
	_, e = r.UpdateProject(ctx, loser.ID, ProjectPatch{StoryID: ptr(&a)})
	var problem core.Error
	if !errors.As(e, &problem) || problem.Kind != core.Conflict {
		t.Fatal(e)
	}
	linked, e := r.ProjectForStory(ctx, a)
	if e != nil || linked == nil || linked.ID == loser.ID || linked.ID != winner.ID {
		t.Fatal(linked, e)
	}
	ok, e := r.LinkStoryIfUnlinked(ctx, loser.ID, b)
	if e != nil || !ok {
		t.Fatal(ok, e)
	}
	ok, e = r.LinkStoryIfUnlinked(ctx, loser.ID, a)
	if e != nil || ok {
		t.Fatal(ok, e)
	}
	row, e := r.GetProject(ctx, loser.ID)
	if e != nil || row.StoryID == nil || *row.StoryID != b {
		t.Fatal(row, e)
	}
	other, e := r.CreateProject(ctx, projectInput("swarm", nil))
	if e != nil {
		t.Fatal(e)
	}
	_, e = r.LinkStoryIfUnlinked(ctx, other.ID, a)
	if !errors.As(e, &problem) || problem.Kind != core.Conflict {
		t.Fatal(e)
	}
}
func TestSourceSwarmAgentScheduleNullKeepsAndCursorMerge(t *testing.T) {
	r := New(privateStore(t))
	ctx := context.Background()
	schedule := json.RawMessage(`{"cadence":"daily","at":"09:00","enabled":true,"directive":"d"}`)
	a, e := r.CreateAgent(ctx, agentInput("swarm", &schedule))
	if e != nil {
		t.Fatal(e)
	}
	obj, e := orderedjson.Decode(*a.Schedule)
	if e != nil {
		t.Fatal(e)
	}
	if _, ok := obj.(*orderedjson.Object).Get("armed_at"); !ok {
		t.Fatal(a)
	}
	kept, e := r.UpdateAgent(ctx, a.ID, AgentPatch{Name: ptr("x")})
	if e != nil || kept.Schedule == nil || string(*kept.Schedule) != string(*a.Schedule) {
		t.Fatal(kept, e)
	}
	cleared, e := r.UpdateAgent(ctx, a.ID, AgentPatch{Schedule: ptr[*json.RawMessage](nil)})
	if e != nil || cleared.Schedule != nil {
		t.Fatal(cleared, e)
	}
	cur := json.RawMessage(`{"cadence":"interval","every_min":60,"enabled":true,"directive":"a","last_run":"2026-10-05T09:00:00+00:00","armed_at":"old"}`)
	incoming := json.RawMessage(`{"cadence":"interval","every_min":60,"enabled":true,"directive":"b","last_run":null}`)
	next, e := MergeAgentSchedule(&cur, incoming, "now")
	if e != nil {
		t.Fatal(e)
	}
	o, e := orderedjson.Decode(next)
	if e != nil {
		t.Fatal(e)
	}
	m := o.(*orderedjson.Object)
	for k, want := range map[string]string{"last_run": "2026-10-05T09:00:00+00:00", "armed_at": "old", "directive": "b"} {
		v, _ := m.Get(k)
		if v != want {
			t.Fatal(k, v, want)
		}
	}
	incoming = json.RawMessage(`{"cadence":"interval","every_min":30,"enabled":true,"directive":"b"}`)
	next, e = MergeAgentSchedule(&cur, incoming, "new")
	if e != nil {
		t.Fatal(e)
	}
	o, _ = orderedjson.Decode(next)
	v, _ := o.(*orderedjson.Object).Get("armed_at")
	if v != "new" {
		t.Fatal(v)
	}
}
