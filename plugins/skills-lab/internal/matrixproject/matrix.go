// Package matrixproject turns the authorized Skills Lab evaluator snapshot into its grid.
package matrixproject

import "errors"

type Input struct {
	ExpectedCells uint64 `json:"expected_cells"`
	MatrixStatus  string `json:"matrix_status"`
	Runs          []Run  `json:"runs"`
}

type Run struct {
	EvalID         string   `json:"eval_id"`
	Provider       string   `json:"provider"`
	Skill          string   `json:"skill"`
	Prompt         string   `json:"prompt"`
	Status         string   `json:"status"`
	CompositeScore *float64 `json:"composite_score"`
	BestIteration  *uint32  `json:"best_iteration"`
	Proofs         []Proof  `json:"proofs"`
}

type Proof struct {
	Iteration uint32 `json:"iteration"`
	Status    string `json:"status"`
}

type Cell struct {
	EvalID         string   `json:"eval_id"`
	Provider       string   `json:"provider"`
	Skill          string   `json:"skill"`
	Prompt         string   `json:"prompt"`
	Status         string   `json:"status"`
	CompositeScore *float64 `json:"composite_score"`
	ProofStatus    string   `json:"proof_status"`
	BestIteration  *uint32  `json:"best_iteration"`
}

type Projection struct {
	Cells          []Cell `json:"cells"`
	TerminalStatus string `json:"terminal_status"`
}

// Project keeps the host's read order and emits a terminal state only when all
// expected cells exist and none are still running. The host persists transitions.
func Project(input Input) (Projection, error) {
	view := Projection{Cells: make([]Cell, 0, len(input.Runs))}
	allTerminal := input.ExpectedCells > 0 && uint64(len(input.Runs)) == input.ExpectedCells
	allDone := true
	for _, run := range input.Runs {
		switch run.Status {
		case "running":
			allTerminal, allDone = false, false
		case "error", "cancelled":
			allDone = false
		case "done":
		default:
			return Projection{}, errors.New("invalid skill evaluation status")
		}
		proof := ""
		if run.BestIteration != nil {
			for _, snapshot := range run.Proofs {
				if snapshot.Iteration == *run.BestIteration {
					proof = snapshot.Status
					break
				}
			}
		}
		view.Cells = append(view.Cells, Cell{
			EvalID: run.EvalID, Provider: run.Provider, Skill: run.Skill, Prompt: run.Prompt, Status: run.Status,
			CompositeScore: run.CompositeScore, ProofStatus: proof, BestIteration: run.BestIteration,
		})
	}
	if allTerminal && input.MatrixStatus == "running" {
		view.TerminalStatus = "error"
		if allDone {
			view.TerminalStatus = "done"
		}
	}
	return view, nil
}
