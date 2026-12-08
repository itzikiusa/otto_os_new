package cadence

import "errors"

const (
	MaxRetryAttempts  uint32 = 3
	MaxRetryBackoffMs uint64 = 20_000
)

var retryBackoffMs = [3]uint64{3_000, 10_000, 20_000}

// RetryInput carries only structured, scope-free turn outcome tags so raw
// provider error text, prompts, secrets and user identities never cross the
// worker boundary.
type RetryInput struct {
	Attempt     uint32  `json:"attempt"`
	MaxAttempts uint32  `json:"max_attempts"`
	Mode        string  `json:"mode"`
	Ended       string  `json:"ended"`
	TurnStatus  *string `json:"turn_status,omitempty"`
	ErrorClass  *string `json:"error_class,omitempty"`
	Retryable   *bool   `json:"retryable,omitempty"`
	Canceled    bool    `json:"canceled"`
}

// RetryPlan is the bounded retry decision for one failed Personal Agents
// Threads attempt. The host retains session creation, admission checks,
// cancellation, backoff waits, restart recovery and run settlement.
type RetryPlan struct {
	Retry     bool   `json:"retry"`
	BackoffMs uint64 `json:"backoff_ms"`
	Reason    string `json:"reason"`
}

// PlanRetry validates structured turn-failure inputs and returns whether a
// Personal Agents Threads run may perform another bounded attempt.
func PlanRetry(in RetryInput) (RetryPlan, error) {
	if in.Attempt < 1 || in.MaxAttempts < 1 || in.MaxAttempts > MaxRetryAttempts {
		return RetryPlan{}, errors.New("invalid retry attempt bounds")
	}
	switch in.Mode {
	case "scheduled", "directed", "proactive":
	default:
		return RetryPlan{}, errors.New("invalid retry mode")
	}
	switch in.Ended {
	case "settled", "cancelled", "deadline", "no_progress", "background_limit",
		"loop_guard", "server_restart", "create_failed", "empty_report", "report_error":
	default:
		return RetryPlan{}, errors.New("invalid retry ended state")
	}
	if in.TurnStatus != nil {
		switch *in.TurnStatus {
		case "pending", "running", "completed", "interrupted", "failed", "cancelled":
		default:
			return RetryPlan{}, errors.New("invalid retry turn status")
		}
	}
	if in.ErrorClass != nil {
		switch *in.ErrorClass {
		case "provider", "auth", "usage_limit":
		default:
			return RetryPlan{}, errors.New("invalid retry error class")
		}
	}

	if in.Canceled || in.Ended == "cancelled" || (in.TurnStatus != nil && *in.TurnStatus == "cancelled") {
		return RetryPlan{Retry: false, BackoffMs: 0, Reason: "canceled"}, nil
	}
	if in.TurnStatus != nil && *in.TurnStatus == "interrupted" {
		return RetryPlan{Retry: false, BackoffMs: 0, Reason: "interrupted"}, nil
	}
	if in.Ended == "server_restart" {
		return RetryPlan{Retry: false, BackoffMs: 0, Reason: "server_restart"}, nil
	}
	if in.Mode == "proactive" {
		return RetryPlan{Retry: false, BackoffMs: 0, Reason: "proactive_no_retry"}, nil
	}
	if in.Attempt >= in.MaxAttempts {
		return RetryPlan{Retry: false, BackoffMs: 0, Reason: "attempts_exhausted"}, nil
	}
	if in.ErrorClass != nil && (*in.ErrorClass == "auth" || *in.ErrorClass == "usage_limit") {
		return RetryPlan{Retry: false, BackoffMs: 0, Reason: "non_retryable_class"}, nil
	}
	if in.Retryable != nil && !*in.Retryable {
		return RetryPlan{Retry: false, BackoffMs: 0, Reason: "non_retryable_failure"}, nil
	}

	switch in.Ended {
	case "loop_guard", "background_limit", "report_error":
		return RetryPlan{Retry: false, BackoffMs: 0, Reason: "non_retryable_end"}, nil
	case "create_failed":
		return RetryPlan{Retry: true, BackoffMs: backoffForAttempt(in.Attempt), Reason: "create_failed"}, nil
	case "no_progress", "deadline":
		return RetryPlan{Retry: true, BackoffMs: backoffForAttempt(in.Attempt), Reason: "stuck"}, nil
	case "empty_report":
		return RetryPlan{Retry: true, BackoffMs: backoffForAttempt(in.Attempt), Reason: "empty_report"}, nil
	case "settled":
		return RetryPlan{Retry: true, BackoffMs: backoffForAttempt(in.Attempt), Reason: "provider_failed"}, nil
	default:
		return RetryPlan{Retry: false, BackoffMs: 0, Reason: "non_retryable_end"}, nil
	}
}

func backoffForAttempt(attempt uint32) uint64 {
	idx := int(attempt - 1)
	if idx < 0 {
		idx = 0
	}
	if idx >= len(retryBackoffMs) {
		idx = len(retryBackoffMs) - 1
	}
	return retryBackoffMs[idx]
}
