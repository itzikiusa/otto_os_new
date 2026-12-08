package daemon

import (
	"path/filepath"
	"strings"
	"time"

	"otto/internal/personalagents"
)

const (
	envPersonalAgentsDeliveryWorker  = "OTTO_ENABLE_PERSONAL_AGENTS_DELIVERY"
	envPersonalAgentsProactiveWorker = "OTTO_PERSONAL_AGENTS_PROACTIVE_WORKER"
)

// resolveInstalledPersonalAgentsDeliveryPlanner negotiates an optional
// scope-free delivery deduplication planner backed by the verified active
// first-party "personal-agents" package worker. Strictly opt-in via
// OTTO_ENABLE_PERSONAL_AGENTS_DELIVERY=1 and verified via the host's canonical
// active.json + otto-plugin.json + SHA-256 checks. Returning nil preserves
// native host delivery hashing and leaves database authority, secret store
// access, and late-cancel terminal CAS ownership strictly in the daemon.
func resolveInstalledPersonalAgentsDeliveryPlanner(
	pluginRoot string,
	lookup func(string) (string, bool),
	timeout time.Duration,
) personalagents.DeliveryPlannerFunc {
	if pluginRoot == "" || lookup == nil {
		return nil
	}
	raw, ok := lookup(envPersonalAgentsDeliveryWorker)
	if !ok || strings.TrimSpace(raw) != "1" {
		return nil
	}
	version, ok := verifiedActiveFirstPartyVersion(pluginRoot, "personal-agents")
	if !ok {
		return nil
	}
	versionDir := filepath.Join(pluginRoot, "personal-agents", "versions", version)
	return personalagents.NewToggledDeliveryPlanner(true, versionDir, timeout)
}

// resolveInstalledPersonalAgentsProactivePlanner negotiates an optional
// scope-free proactive goal selection planner backed by the verified active
// first-party "personal-agents" package worker (op="plan", proactive batch).
// Strictly opt-in via OTTO_PERSONAL_AGENTS_PROACTIVE_WORKER=1; returning nil
// preserves native NextProactiveGoal while keeping database reads, run claims,
// budget stamps, and supervisor stop ownership strictly in the host.
func resolveInstalledPersonalAgentsProactivePlanner(
	pluginRoot string,
	lookup func(string) (string, bool),
	timeout time.Duration,
) personalagents.ProactivePlannerFunc {
	if pluginRoot == "" || lookup == nil {
		return nil
	}
	raw, ok := lookup(envPersonalAgentsProactiveWorker)
	if !ok || strings.TrimSpace(raw) != "1" {
		return nil
	}
	version, ok := verifiedActiveFirstPartyVersion(pluginRoot, "personal-agents")
	if !ok {
		return nil
	}
	versionDir := filepath.Join(pluginRoot, "personal-agents", "versions", version)
	return personalagents.NewToggledProactivePlanner(true, versionDir, timeout)
}
