package producthttp

import "otto/internal/improve"

// UsesImprovement observes the exact engine captured by this HTTP owner. It
// reports identity, not readiness; constructors separately validate store/bus.
func (h *Handler) UsesImprovement(engine *improve.Engine) bool {
	return h != nil && engine != nil && h.o.Improvement == engine
}
