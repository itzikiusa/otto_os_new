package automation

import "encoding/json"

type ScheduledTaskPreset struct {
	ID                   string          `json:"id"`
	Name                 string          `json:"name"`
	Description          string          `json:"description"`
	Kind                 string          `json:"kind"`
	Prompt               string          `json:"prompt"`
	Schedule             json.RawMessage `json:"schedule"`
	SuggestedDestination json.RawMessage `json:"suggested_destination"`
	Skill                *string         `json:"skill"`
}

// BuiltinScheduledPresets mirrors the four source templates and returns a fresh
// snapshot, including fresh Value bytes, so callers cannot mutate the catalog.
func BuiltinScheduledPresets() []ScheduledTaskPreset {
	return []ScheduledTaskPreset{
		{ID: "ticket-followup-review", Name: "Processed-ticket follow-up review", Description: "Hourly: re-analyze tickets updated in the last 24h, check for new post-triage comments, and produce a follow-up report.", Kind: "agent_prompt", Prompt: "Go over every ticket that was updated in the last 24 hours. Using the Jira/Atlassian tools available to you, re-analyze each one and check for new comments since it was last triaged. Produce a Markdown report titled \"Processed-ticket follow-up review\" whose summary lists: number Reviewed, number with New post-triage comments, any Improvements found (or \"No durable skill/memory improvements needed\"), and a Terminal/no-refetch count. Then, after a `---` rule, give the per-ticket details.", Schedule: json.RawMessage(`{"cadence": "interval", "every_min": 60}`), SuggestedDestination: json.RawMessage(`{"type": "none"}`), Skill: nil},
		{ID: "weekly-security-scan", Name: "Weekly security scan", Description: "Weekly: run a security review of the repository in an isolated worktree and report findings. Notifies only when findings change.", Kind: "agent_prompt", Prompt: "Perform a security review of the code in this repository. Look for injection, authn/authz gaps, SSRF, secret handling, unsafe deserialization, and path-traversal issues. Produce a Markdown report titled \"Security scan\" whose summary states the count of High/Medium/Low findings (or \"No new findings\"), then after a `---` rule, list each finding with file:line, severity, and a suggested fix. Do not modify any files.", Schedule: json.RawMessage(`{"cadence": "cron", "expr": "0 8 * * 1"}`), SuggestedDestination: json.RawMessage(`{"type": "none"}`), Skill: scheduledPresetSkill("security-review")},
		{ID: "weekly-code-review", Name: "Weekly code-quality review", Description: "Weekly: review recent changes for quality/maintainability in an isolated worktree and report. Attach a proof pack.", Kind: "agent_prompt", Prompt: "Review the repository's recent changes (last 7 days of commits) for code quality: correctness risks, missing tests, error handling, and maintainability. Produce a Markdown report titled \"Code-quality review\" whose summary lists the top issues by area, then after a `---` rule give per-issue detail with file:line and a concrete suggestion. Do not modify files.", Schedule: json.RawMessage(`{"cadence": "weekly", "at": "08:00", "weekday": 0}`), SuggestedDestination: json.RawMessage(`{"type": "none"}`), Skill: scheduledPresetSkill("code-review")},
		{ID: "weekly-dependency-scan", Name: "Weekly dependency / PR scan", Description: "Weekly: check for outdated or vulnerable dependencies and stale open PRs, and report what needs attention.", Kind: "agent_prompt", Prompt: "Inspect this repository's dependency manifests and lockfiles for outdated or known-vulnerable dependencies, and list any open pull requests that look stale or unmerged. Produce a Markdown report titled \"Dependency & PR scan\" whose summary lists counts (outdated, vulnerable, stale PRs), then after a `---` rule give the specifics with suggested upgrades. Do not modify files.", Schedule: json.RawMessage(`{"cadence": "cron", "expr": "0 9 * * 1"}`), SuggestedDestination: json.RawMessage(`{"type": "none"}`), Skill: nil},
	}
}
func scheduledPresetSkill(v string) *string { return &v }
