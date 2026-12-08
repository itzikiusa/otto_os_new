package workflows

import (
	"errors"
	"strings"
)

// ErrGitCapabilityUnavailable identifies neutral/no-Git workflow refusal.
var ErrGitCapabilityUnavailable = errors.New("git capability unavailable in neutral workflow mode")

// IsNeutralGitRefusal reports whether err (or a persisted run/node error text)
// represents a fail-closed refusal caused by an absent Git workflow host.
func IsNeutralGitRefusal(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrGitCapabilityUnavailable) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "actual Git workflow host unavailable") ||
		strings.Contains(msg, "workflow context host unsupported in pure driver: repos")
}
