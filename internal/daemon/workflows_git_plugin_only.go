//go:build otto_git_plugin_only

package daemon

import "otto/internal/workflowhttp"

func newDaemonWorkflowRepoLocator(workflowHostOptions) workflowhttp.RepoLocator {
	return workflowhttp.NewNeutralRepoLocator()
}
