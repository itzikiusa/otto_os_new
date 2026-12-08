package ottoserver

// WorkspaceRulesNeverApply exposes the existing source predicate to rule-write
// validation. Runtime resolution and HTTP admission share this single policy.
func WorkspaceRulesNeverApply(tool string) bool { return workspaceRulesNeverApply(tool) }
