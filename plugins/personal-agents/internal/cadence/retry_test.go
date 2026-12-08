package cadence

import "testing"

func strOpt(s string) *string { return &s }
func boolOpt(b bool) *bool    { return &b }

func TestPlanRetryExactOneRetryStopInterruptedRestartAndClasses(t *testing.T) {
	cases := []struct {
		name string
		in   RetryInput
		want RetryPlan
	}{
		{
			name: "scheduled_provider_failure_retries_once",
			in: RetryInput{
				Attempt:     1,
				MaxAttempts: 2,
				Mode:        "scheduled",
				Ended:       "settled",
				TurnStatus:  strOpt("failed"),
				ErrorClass:  strOpt("provider"),
			},
			want: RetryPlan{Retry: true, BackoffMs: 3000, Reason: "provider_failed"},
		},
		{
			name: "second_attempt_exhausts_exact_one_retry",
			in: RetryInput{
				Attempt:     2,
				MaxAttempts: 2,
				Mode:        "scheduled",
				Ended:       "settled",
				TurnStatus:  strOpt("failed"),
				ErrorClass:  strOpt("provider"),
			},
			want: RetryPlan{Retry: false, BackoffMs: 0, Reason: "attempts_exhausted"},
		},
		{
			name: "user_stop_never_retries",
			in: RetryInput{
				Attempt:     1,
				MaxAttempts: 2,
				Mode:        "scheduled",
				Ended:       "settled",
				TurnStatus:  strOpt("failed"),
				ErrorClass:  strOpt("provider"),
				Canceled:    true,
			},
			want: RetryPlan{Retry: false, BackoffMs: 0, Reason: "canceled"},
		},
		{
			name: "ended_cancelled_never_retries",
			in: RetryInput{
				Attempt:     1,
				MaxAttempts: 2,
				Mode:        "directed",
				Ended:       "cancelled",
			},
			want: RetryPlan{Retry: false, BackoffMs: 0, Reason: "canceled"},
		},
		{
			name: "thread_interrupted_turn_never_retries",
			in: RetryInput{
				Attempt:     1,
				MaxAttempts: 2,
				Mode:        "scheduled",
				Ended:       "settled",
				TurnStatus:  strOpt("interrupted"),
			},
			want: RetryPlan{Retry: false, BackoffMs: 0, Reason: "interrupted"},
		},
		{
			name: "server_restart_never_retries_in_process",
			in: RetryInput{
				Attempt:     1,
				MaxAttempts: 2,
				Mode:        "scheduled",
				Ended:       "server_restart",
			},
			want: RetryPlan{Retry: false, BackoffMs: 0, Reason: "server_restart"},
		},
		{
			name: "proactive_never_retries",
			in: RetryInput{
				Attempt:     1,
				MaxAttempts: 2,
				Mode:        "proactive",
				Ended:       "settled",
				TurnStatus:  strOpt("failed"),
				ErrorClass:  strOpt("provider"),
			},
			want: RetryPlan{Retry: false, BackoffMs: 0, Reason: "proactive_no_retry"},
		},
		{
			name: "auth_error_never_retries",
			in: RetryInput{
				Attempt:     1,
				MaxAttempts: 2,
				Mode:        "scheduled",
				Ended:       "settled",
				TurnStatus:  strOpt("failed"),
				ErrorClass:  strOpt("auth"),
			},
			want: RetryPlan{Retry: false, BackoffMs: 0, Reason: "non_retryable_class"},
		},
		{
			name: "usage_limit_never_retries",
			in: RetryInput{
				Attempt:     1,
				MaxAttempts: 2,
				Mode:        "scheduled",
				Ended:       "settled",
				TurnStatus:  strOpt("failed"),
				ErrorClass:  strOpt("usage_limit"),
			},
			want: RetryPlan{Retry: false, BackoffMs: 0, Reason: "non_retryable_class"},
		},
		{
			name: "permanent_create_failed_permission_error_never_retries",
			in: RetryInput{
				Attempt:     1,
				MaxAttempts: 2,
				Mode:        "scheduled",
				Ended:       "create_failed",
				Retryable:   boolOpt(false),
			},
			want: RetryPlan{Retry: false, BackoffMs: 0, Reason: "non_retryable_failure"},
		},
		{
			name: "transient_create_failed_retries_with_second_backoff_tier",
			in: RetryInput{
				Attempt:     2,
				MaxAttempts: 3,
				Mode:        "scheduled",
				Ended:       "create_failed",
				Retryable:   boolOpt(true),
			},
			want: RetryPlan{Retry: true, BackoffMs: 10000, Reason: "create_failed"},
		},
		{
			name: "no_progress_retries_as_stuck",
			in: RetryInput{
				Attempt:     1,
				MaxAttempts: 2,
				Mode:        "directed",
				Ended:       "no_progress",
			},
			want: RetryPlan{Retry: true, BackoffMs: 3000, Reason: "stuck"},
		},
		{
			name: "empty_report_retries",
			in: RetryInput{
				Attempt:     1,
				MaxAttempts: 2,
				Mode:        "scheduled",
				Ended:       "empty_report",
				TurnStatus:  strOpt("completed"),
			},
			want: RetryPlan{Retry: true, BackoffMs: 3000, Reason: "empty_report"},
		},
		{
			name: "report_read_error_does_not_retry",
			in: RetryInput{
				Attempt:     1,
				MaxAttempts: 2,
				Mode:        "scheduled",
				Ended:       "report_error",
			},
			want: RetryPlan{Retry: false, BackoffMs: 0, Reason: "non_retryable_end"},
		},
		{
			name: "loop_guard_does_not_retry",
			in: RetryInput{
				Attempt:     1,
				MaxAttempts: 2,
				Mode:        "scheduled",
				Ended:       "loop_guard",
			},
			want: RetryPlan{Retry: false, BackoffMs: 0, Reason: "non_retryable_end"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := PlanRetry(tc.in)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestPlanRetryRejectsInvalidInputs(t *testing.T) {
	bad := []RetryInput{
		{Attempt: 0, MaxAttempts: 2, Mode: "scheduled", Ended: "settled"},
		{Attempt: 1, MaxAttempts: 0, Mode: "scheduled", Ended: "settled"},
		{Attempt: 1, MaxAttempts: MaxRetryAttempts + 1, Mode: "scheduled", Ended: "settled"},
		{Attempt: 1, MaxAttempts: 2, Mode: "unknown", Ended: "settled"},
		{Attempt: 1, MaxAttempts: 2, Mode: "scheduled", Ended: "bogus"},
		{Attempt: 1, MaxAttempts: 2, Mode: "scheduled", Ended: "settled", TurnStatus: strOpt("bogus")},
		{Attempt: 1, MaxAttempts: 2, Mode: "scheduled", Ended: "settled", ErrorClass: strOpt("bogus")},
	}
	for i, in := range bad {
		if _, err := PlanRetry(in); err == nil {
			t.Fatalf("case %d unexpectedly succeeded", i)
		}
	}
}
