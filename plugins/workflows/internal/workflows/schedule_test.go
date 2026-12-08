package workflows

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestRunOrderWaitsForEarlierNode(t *testing.T) {
	g := graphOf([]string{"s", "a1", "b1", "a2", "b2", "a3"},
		[][2]string{{"s", "a1"}, {"s", "b1"}, {"a1", "a2"}, {"b1", "b2"}, {"a2", "a3"}})
	s := schedulerFor(t, g, Init{}, 4)
	wantStarts(t, s, Start{Kind: Run, Index: 0, Step: 1})
	s.Settle(0, succeeded())
	wantStarts(t, s, Start{Kind: Run, Index: 1, Step: 2, Sources: []string{"s"}}, Start{Kind: Run, Index: 2, Step: 3, Sources: []string{"s"}})
	s.Settle(2, succeeded())
	wantStarts(t, s)
	if blocker, waiting := s.RunOrderWait(); blocker != 3 || !reflect.DeepEqual(waiting, []int{4}) {
		t.Fatalf("expected b2 to wait for a2, got %d %v", blocker, waiting)
	}
	s.Settle(1, succeeded())
	wantStarts(t, s, Start{Kind: Run, Index: 3, Step: 4, Sources: []string{"a1"}}, Start{Kind: Run, Index: 4, Step: 5, Sources: []string{"b1"}})
	s.Settle(4, succeeded())
	s.Settle(3, succeeded())
	wantStarts(t, s, Start{Kind: Run, Index: 5, Step: 6, Sources: []string{"a2"}})
	s.Settle(5, succeeded())
	if !s.Finished() {
		t.Fatal("graph must finish")
	}
}

func TestHeldStepKeepsItsNumberAndBlocksLaterPureNode(t *testing.T) {
	g := graphOf([]string{"s", "a", "b", "c"}, [][2]string{{"s", "a"}, {"s", "b"}, {"s", "c"}})
	g.Nodes[1].Kind, g.Nodes[2].Kind = "agent_prompt", "agent_prompt"
	s := schedulerFor(t, g, Init{}, 1)
	wantStarts(t, s, Start{Kind: Run, Index: 0, Step: 1})
	s.Settle(0, succeeded())
	wantStarts(t, s, Start{Kind: Run, Index: 1, Step: 2, Sources: []string{"s"}}, Start{Kind: Queue, Index: 2, Step: 3, Sources: []string{"s"}})
	wantStarts(t, s)
	if blocker, waiting := s.RunOrderWait(); blocker != 2 || !reflect.DeepEqual(waiting, []int{3}) {
		t.Fatalf("expected pure c to wait for held b, got %d %v", blocker, waiting)
	}
	s.Settle(1, succeeded())
	wantStarts(t, s, Start{Kind: Run, Index: 2, Step: 3, Sources: []string{"s"}}, Start{Kind: Run, Index: 3, Step: 4, Sources: []string{"s"}})
	if used, limit := s.Slots(); used != 1 || limit != 1 {
		t.Fatalf("pure node must not consume a slot, got %d/%d", used, limit)
	}
}

func TestResumeKeepsStepNumberAndDistinguishesOldSkips(t *testing.T) {
	g := graphOf([]string{"a", "chat", "branch", "c"}, [][2]string{{"a", "chat"}, {"a", "branch"}, {"chat", "c"}})
	prior := []PriorNode{
		{ID: "a", Status: "success", Step: pointer(uint32(9))},
		{ID: "chat", Status: "skipped", Started: true},
		{ID: "branch", Status: "skipped"},
		{ID: "c", Status: "pending"},
	}
	s := schedulerFor(t, g, Init{
		States: prior, Prior: prior, HasOutput: map[string]bool{"a": true, "chat": true}, ContinueUnfinished: true,
	}, 4)
	wantStarts(t, s, Start{Kind: Adopt, Index: 0, Step: 9}, Start{Kind: Adopt, Index: 1, Step: 10},
		Start{Kind: Adopt, Index: 2}, Start{Kind: Run, Index: 3, Step: 11, Sources: []string{"chat"}})
}

func TestPartialScopeAndBranchSkipsPreserveDecisions(t *testing.T) {
	g := graphOf([]string{"past", "entry", "optional", "fail", "after"},
		[][2]string{{"past", "entry"}, {"entry", "optional"}, {"entry", "fail"}, {"fail", "after"}})
	s := schedulerFor(t, g, Init{RunSet: map[string]bool{"entry": true, "optional": true, "fail": true, "after": true}}, 4)
	wantStarts(t, s, Start{Kind: Skip, Index: 0, Why: OutsideScope}, Start{Kind: Run, Index: 1, Step: 1})
	s.Settle(1, Outcome{HasOutput: true, InactiveEdges: []string{"entry-optional"}})
	wantStarts(t, s, Start{Kind: Skip, Index: 2, Why: Branch}, Start{Kind: Run, Index: 3, Step: 2, Sources: []string{"entry"}})
	s.Settle(3, Outcome{Errored: true})
	wantStarts(t, s, Start{Kind: Skip, Index: 4, Why: Upstream})
	if !s.Finished() {
		t.Fatal("branch and error skips must settle")
	}
}

func TestStepSlotKindsAndCycleRejection(t *testing.T) {
	for _, test := range []struct {
		node Node
		want bool
	}{
		{Node{Kind: "script"}, true},
		{Node{Kind: "product_publish"}, true},
		{Node{Kind: "prepare_context", Params: json.RawMessage(`{"prompt":"Go"}`)}, true},
		{Node{Kind: "prepare_context", Params: json.RawMessage(`{"prompt":" "}`)}, false},
		{Node{Kind: "prepare_context", Params: json.RawMessage(`{"Prompt":"Go"}`)}, false},
		{Node{Kind: "human_approval"}, false},
	} {
		if got := TakesStepSlot(test.node); got != test.want {
			t.Fatalf("%s %s: slot=%v, want %v", test.node.Kind, test.node.Params, got, test.want)
		}
	}
	g := graphOf([]string{"a", "b"}, [][2]string{{"a", "b"}, {"b", "a"}})
	if _, err := NewScheduler(g, Init{}, 4); err == nil {
		t.Fatal("cyclic graph accepted")
	}
}

func pointer[T any](v T) *T { return &v }

func succeeded() Outcome { return Outcome{HasOutput: true} }

func graphOf(ids []string, links [][2]string) Graph {
	g := Graph{}
	for _, id := range ids {
		g.Nodes = append(g.Nodes, Node{ID: id, Kind: "log"})
	}
	for _, link := range links {
		g.Edges = append(g.Edges, Edge{ID: link[0] + "-" + link[1], Source: link[0], Target: link[1]})
	}
	return g
}

func schedulerFor(t *testing.T, g Graph, init Init, cap int) *Scheduler {
	t.Helper()
	s, err := NewScheduler(g, init, cap)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func wantStarts(t *testing.T, s *Scheduler, want ...Start) {
	t.Helper()
	got := s.Startable()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("start decisions\ngot  %+v\nwant %+v", got, want)
	}
}
