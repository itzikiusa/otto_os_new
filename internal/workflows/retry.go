package workflows

import (
	"encoding/json"
	"otto/internal/textutil"
	"strings"
)

func OutcomeError(output json.RawMessage) *string {
	var m map[string]json.RawMessage
	if json.Unmarshal(output, &m) != nil {
		return nil
	}
	var s string
	if json.Unmarshal(m["_workflow_error"], &s) != nil {
		return nil
	}
	return &s
}
func wholeNumber(s, needle string) bool {
	for start := 0; start < len(s); {
		i := strings.Index(s[start:], needle)
		if i < 0 {
			return false
		}
		i += start
		j := i + len(needle)
		if (i == 0 || s[i-1] < '0' || s[i-1] > '9') && (j == len(s) || s[j] < '0' || s[j] > '9') {
			return true
		}
		start = i + 1
	}
	return false
}
func spawnFailure(s string) bool {
	if strings.Contains(s, "pty spawn") {
		return true
	}
	for _, lead := range []string{"failed to spawn ", "internal error: spawn ", "spawn "} {
		for start := 0; start < len(s); {
			i := strings.Index(s[start:], lead)
			if i < 0 {
				break
			}
			i += start
			if lead != "spawn " || i == 0 {
				for _, program := range []string{"claude", "codex", "agy", "gemini", "/", "shell"} {
					if strings.HasPrefix(s[i+len(lead):], program) {
						return true
					}
				}
			}
			start = i + 1
		}
	}
	return false
}
func RetryClass(message string) string {
	s := strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, message)
	switch {
	case wholeNumber(s, "529"):
		return "provider overloaded: 529"
	case strings.Contains(s, "overloaded"):
		return "provider overloaded"
	case strings.Contains(s, "rate limit"):
		return "rate limit"
	case strings.Contains(s, "too many open files") || strings.Contains(s, "dup of fd"):
		return "fd exhaustion"
	case spawnFailure(s):
		return "spawn failure"
	}
	return ""
}

type RetryWait struct {
	SleepMS     uint64
	MaxAttempts uint32
	Reason      string
}

func RetryBackoff(message string, p RetryPolicy, attempt uint32, backoff, jitter uint64) *RetryWait {
	if p.MaxAttempts == 0 {
		return nil
	}
	wait := RetryWait{SleepMS: backoff, MaxAttempts: p.MaxAttempts, Reason: textutil.ClipBytes(message, 120)}
	if class := RetryClass(message); class != "" {
		wait.SleepMS = max(backoff, 20000) + jitter
		wait.MaxAttempts = max(p.MaxAttempts, 4)
		wait.Reason = class
	}
	if attempt > wait.MaxAttempts {
		return nil
	}
	return &wait
}
func ResolveRetry(node Node) RetryPolicy {
	if node.Retry != nil {
		return node.Retry.Clamped()
	}
	var p map[string]json.RawMessage
	_ = json.Unmarshal(node.Params, &p)
	if raw, ok := p["retry"]; ok {
		if r, e := ParseRetryPolicy(raw); e == nil {
			return r.Clamped()
		}
	}
	var prompt string
	_ = json.Unmarshal(p["prompt"], &prompt)
	if node.Kind == "agent_prompt" || (node.Kind == "prepare_context" && strings.TrimSpace(prompt) != "") {
		return RetryPolicy{MaxAttempts: 2, BackoffMS: 2000, Factor: 2}.Clamped()
	}
	return RetryPolicy{Factor: 2}
}
func IsRetryable(kind string) bool { return kind != "human_approval" && kind != "manual_trigger" }
