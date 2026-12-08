package matrixproject

import (
	"reflect"
	"testing"
)

func TestProjectUsesFirstScoredMatchingIterationAndPreservesRows(t *testing.T) {
	first, score := uint32(2), 87.25
	in := Input{ExpectedCells: 2, MatrixStatus: "running", Runs: []Run{
		{EvalID: "older", Provider: "codex", Skill: "alpha", Status: "done", BestIteration: &first, CompositeScore: &score,
			Proofs: []Proof{{1, "passed"}, {2, ""}, {2, "failed"}}},
		{EvalID: "newer", Status: "done", Proofs: []Proof{{2, "ignored"}}},
	}}
	got, err := Project(in)
	want := []Cell{
		{EvalID: "older", Provider: "codex", Skill: "alpha", Status: "done", BestIteration: &first, CompositeScore: &score},
		{EvalID: "newer", Status: "done"},
	}
	if err != nil || !reflect.DeepEqual(got.Cells, want) || got.TerminalStatus != "done" {
		t.Fatalf("projection = %+v, %v", got, err)
	}
	in.Runs[0].Proofs = []Proof{{1, "failed"}, {2, "passed"}}
	got, err = Project(in)
	if err != nil || got.Cells[0].ProofStatus != "passed" {
		t.Fatalf("best iteration proof = %+v, %v", got, err)
	}
}

func TestTerminalStatusMatchesNativeMatrix(t *testing.T) {
	for _, tt := range []struct {
		n      uint64
		state  string
		runs   []string
		settle string
	}{
		{0, "running", nil, ""},
		{2, "running", []string{"done"}, ""},
		{1, "running", []string{"done", "done"}, ""},
		{2, "running", []string{"done", "running"}, ""},
		{2, "running", []string{"done", "cancelled"}, "error"},
		{1, "running", []string{"error"}, "error"},
		{2, "cancelled", []string{"done", "done"}, ""},
		{1, "done", []string{"error"}, ""},
	} {
		in := Input{ExpectedCells: tt.n, MatrixStatus: tt.state}
		for _, status := range tt.runs {
			in.Runs = append(in.Runs, Run{Status: status})
		}
		got, err := Project(in)
		if err != nil || got.Cells == nil || got.TerminalStatus != tt.settle {
			t.Fatalf("%+v => %+v, %v", tt, got, err)
		}
	}
	if _, err := Project(Input{ExpectedCells: 1, MatrixStatus: "running", Runs: []Run{{Status: "legacy-invalid"}}}); err == nil {
		t.Fatal("invalid persisted status did not select native fallback")
	}
}
