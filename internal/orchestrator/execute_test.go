package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
)

type testPlanHost struct {
	calls  []string
	spawns int
}

func (h *testPlanHost) SpawnAgent(_ context.Context, provider string) (string, error) {
	h.calls = append(h.calls, "spawn:"+provider)
	h.spawns++
	if h.spawns == 2 {
		return "", errors.New("spawn broke")
	}
	return fmt.Sprint(h.spawns), nil
}
func (h *testPlanHost) OpenConnection(_ context.Context, id string) (string, error) {
	h.calls = append(h.calls, "open:"+id)
	if id == "bad" {
		return "", errors.New("open broke")
	}
	return "connection-session", nil
}
func (h *testPlanHost) Broadcast(_ context.Context, text string) ([]string, error) {
	h.calls = append(h.calls, "broadcast:"+text)
	if text == "bad" {
		return nil, errors.New("broadcast broke")
	}
	return []string{"a", "b"}, nil
}
func (h *testPlanHost) RunCommand(_ context.Context, id, text string) error {
	h.calls = append(h.calls, "run:"+id+":"+text)
	if text == "bad" {
		return errors.New("command broke")
	}
	return nil
}
func TestSourceExecutorSequentialPartialAndContinue(t *testing.T) {
	h := &testPlanHost{}
	plan := ActionPlan{{Kind: SpawnSessions, Provider: "grok", Count: 3}, {Kind: Broadcast, Text: "bad"}, {Kind: OpenConnection, ConnectionID: "bad"}, {Kind: RunCommand, SessionID: "s", Text: "bad"}, {Kind: Broadcast, Text: "ok"}, {Kind: OpenConnection, ConnectionID: "c"}, {Kind: RunCommand, SessionID: "s", Text: "ok"}, {Kind: SpawnSessions, Provider: "grok", Count: 1}}
	got := Execute(context.Background(), plan, h, h)
	details := []string{"spawned 1 of 3 grok session(s): spawn broke", "broadcast failed: broadcast broke", "open connection failed: open broke", "run command failed: command broke", "broadcast to 2 session(s)", "opened connection c", "command sent", "spawned 1 grok session(s)"}
	if len(got.Results) != len(plan) {
		t.Fatal(got)
	}
	for i, r := range got.Results {
		if r.ActionIndex != i || r.Detail != details[i] || r.OK != (i >= 4) || r.SessionIDs == nil {
			t.Fatalf("%+v", r)
		}
	}
	if !reflect.DeepEqual(got.Results[0].SessionIDs, []string{"1"}) || !reflect.DeepEqual(got.Results[6].SessionIDs, []string{"s"}) {
		t.Fatal(got)
	}
	if !reflect.DeepEqual(h.calls, []string{"spawn:grok", "spawn:grok", "broadcast:bad", "open:bad", "run:s:bad", "broadcast:ok", "open:c", "run:s:ok", "spawn:grok"}) {
		t.Fatal(h.calls)
	}
	// Source caps only capacity hint64; it does not silently truncate direct callers.
	many := make(ActionPlan, 65)
	for i := range many {
		many[i] = Action{Kind: Broadcast, Text: "ok"}
	}
	if len(Execute(context.Background(), many, h, h).Results) != 65 {
		t.Fatal("execution truncated")
	}
}
