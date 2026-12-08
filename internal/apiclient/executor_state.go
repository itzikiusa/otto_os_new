package apiclient

import "otto/internal/state"

// State exposes borrowed-owner identity for actual host composition checks.
func (e *Executor) State() *state.Store { return e.repo.store }
