//go:build otto_git_plugin_only

package workflows

import "fmt"

// WorkflowGitHost is unavailable in otto_git_plugin_only builds; callers that
// supply an external GitExecutionHost use ServiceOptions.GitHost instead.
type WorkflowGitHost struct{}

func (h *WorkflowGitHost) clone() *WorkflowGitHost {
	if h == nil {
		return nil
	}
	return &WorkflowGitHost{}
}

func (h *WorkflowGitHost) asGitExecutionHost() GitExecutionHost {
	return nil
}

func (h *WorkflowGitHost) validate() error {
	return fmt.Errorf("workflow Git host is unavailable in otto_git_plugin_only builds")
}
