package apiclient

import "context"

// StepEvaluationResult holds the evaluated assertions and variable extractions
// for one saved automation HTTP step.
type StepEvaluationResult struct {
	Assertions []any
	Passed     bool
	Updates    map[string]any
	Misses     []string
}

// StepEvaluator is an optional stateless seam for evaluating declared saved
// automation step assertions and extractions (e.g., via the verified installed
// otto-plugin-api worker op="automation-step"). Returning an error or nil
// causes runStep to fall back transparently to native host evaluation.
type StepEvaluator func(ctx context.Context, step map[string]any, outcome StepOutcome) (*StepEvaluationResult, error)

func (e *Executor) evaluateStepChecks(ctx context.Context, step map[string]any, outcome StepOutcome, vars map[string]any) ([]any, bool, []string, error) {
	if e.stepEvaluator != nil {
		if res, err := e.stepEvaluator(ctx, step, outcome); err == nil && res != nil {
			for k, v := range res.Updates {
				vars[k] = v
			}
			return res.Assertions, res.Passed, res.Misses, nil
		}
	}
	assertions, passed, err := e.stepAssertions(ctx, step, outcome)
	if err != nil {
		return nil, false, nil, err
	}
	misses := applyExtractions(step, outcome, vars)
	return assertions, passed, misses, nil
}
