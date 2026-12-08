package daemon

import (
	"path/filepath"
	"strings"
	"time"

	"otto/internal/automation"
)

const envPersonalAgentsCadenceWorker = "OTTO_PERSONAL_AGENTS_CADENCE_WORKER"

// resolveInstalledPersonalAgentsCadencePreviewer negotiates an optional
// stateless cadence previewer backed by the verified active first-party
// "personal-agents" package worker. It is strictly opt-in via
// OTTO_PERSONAL_AGENTS_CADENCE_WORKER=1 and uses the host's canonical
// active.json + otto-plugin.json + SHA-256 verification. Returning nil keeps
// native automation.PreviewTaskFireTimes active and leaves saved Personal
// Agents, routines, scheduled tasks, and scheduler ownership untouched.
func resolveInstalledPersonalAgentsCadencePreviewer(
	pluginRoot string,
	lookup func(string) (string, bool),
	timeout time.Duration,
) automation.CadencePreviewFunc {
	if pluginRoot == "" || lookup == nil {
		return nil
	}
	raw, ok := lookup(envPersonalAgentsCadenceWorker)
	if !ok || strings.TrimSpace(raw) != "1" {
		return nil
	}
	version, ok := verifiedActiveFirstPartyVersion(pluginRoot, "personal-agents")
	if !ok {
		return nil
	}
	versionDir := filepath.Join(pluginRoot, "personal-agents", "versions", version)
	return automation.NewToggledCadencePreviewer(true, versionDir, timeout)
}

// resolveInstalledPersonalAgentsCadenceTickPlanner negotiates an optional
// stateless scheduled-task batch tick planner backed by the same verified
// active first-party "personal-agents" package worker. Strictly opt-in via
// OTTO_PERSONAL_AGENTS_CADENCE_WORKER=1; returning nil preserves native
// scheduledDue evaluation with zero worker subprocess spawns.
func resolveInstalledPersonalAgentsCadenceTickPlanner(
	pluginRoot string,
	lookup func(string) (string, bool),
	timeout time.Duration,
) automation.CadenceTickPlannerFunc {
	if pluginRoot == "" || lookup == nil {
		return nil
	}
	raw, ok := lookup(envPersonalAgentsCadenceWorker)
	if !ok || strings.TrimSpace(raw) != "1" {
		return nil
	}
	version, ok := verifiedActiveFirstPartyVersion(pluginRoot, "personal-agents")
	if !ok {
		return nil
	}
	versionDir := filepath.Join(pluginRoot, "personal-agents", "versions", version)
	return automation.NewToggledCadenceTickPlanner(true, versionDir, timeout)
}
