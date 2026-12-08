package agentrun

// PhaseKey exposes the existing oracle identity for source workflow observers.
// Countdown values do not create new identities; no oracle rule is duplicated.
func PhaseKey(phase Phase) [3]any { return phaseKey(phase) }
