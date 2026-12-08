package workgraph

import "strings"

func FromSource(kind WorkKind, raw string) WorkStatus {
	r := asciiLower(raw)
	switch kind {
	case KindSession, KindExternalTrigger:
		switch r {
		case "running", "working":
			return StatusRunning
		case "idle", "reconnectable", "reconnecting", "waiting":
			return StatusWaiting
		case "exited", "done", "closed", "archived":
			return StatusDone
		}
		return StatusRunning
	case KindSwarm:
		switch r {
		case "queued", "draft", "paused":
			return StatusPending
		case "running", "active":
			return StatusRunning
		case "waiting":
			return StatusWaiting
		case "done", "succeeded":
			return StatusSucceeded
		case "error", "failed":
			return StatusFailed
		case "stopped", "aborted", "cancelled", "canceled":
			return StatusCancelled
		}
		return StatusRunning
	case KindGoalLoop:
		switch r {
		case "draft":
			return StatusPending
		case "running":
			return StatusRunning
		case "paused", "waiting":
			return StatusWaiting
		case "blocked":
			return StatusBlocked
		case "succeeded":
			return StatusSucceeded
		case "exhausted", "failed":
			return StatusFailed
		case "stopped", "cancelled", "canceled":
			return StatusCancelled
		}
		return StatusRunning
	case KindWorkflow:
		switch r {
		case "pending", "queued":
			return StatusPending
		case "running":
			return StatusRunning
		case "completed", "success", "succeeded":
			return StatusSucceeded
		case "error", "failed":
			return StatusFailed
		case "canceled", "cancelled":
			return StatusCancelled
		}
		return StatusRunning
	case KindReview:
		switch r {
		case "queued", "pending":
			return StatusPending
		case "running":
			return StatusRunning
		case "done", "succeeded":
			return StatusSucceeded
		case "error", "failed":
			return StatusFailed
		case "cancelled", "canceled":
			return StatusCancelled
		}
		return StatusRunning
	case KindPR:
		switch r {
		case "open", "running":
			return StatusRunning
		case "merged", "closed", "done":
			return StatusDone
		}
		return StatusRunning
	case KindProductStory:
		switch r {
		case "done", "closed", "shipped", "released":
			return StatusDone
		case "blocked":
			return StatusBlocked
		}
		return StatusRunning
	case KindOttoRun:
		switch r {
		case "queued":
			return StatusPending
		case "awaiting_approval":
			return StatusWaiting
		case "completed":
			return StatusSucceeded
		case "failed":
			return StatusFailed
		case "rejected", "cancelled":
			return StatusCancelled
		}
		return StatusRunning
	}
	return StatusRunning
}
func Risk(kind WorkKind, title string) RiskLevel {
	t := asciiLower(title)
	for _, word := range []string{"security", "payment", "auth", "secret", "credential", "wallet", "compliance", "fraud", "prod", "production", "deploy", "migration"} {
		if strings.Contains(t, word) {
			return RiskHigh
		}
	}
	switch kind {
	case KindWorkflow, KindProductStory:
		return RiskLow
	default:
		return RiskMedium
	}
}
