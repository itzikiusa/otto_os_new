//go:build otto_git_plugin_only

package automation

func automationGitHost() AutomationGitHost { return NewNeutralAutomationGitHost() }
