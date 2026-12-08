//go:build otto_git_plugin_only

package daemon

import (
	"context"
	"otto/internal/mcphttp"
	"otto/internal/state"
)

func newDaemonMCPCapabilityGitHost(context.Context, *state.Store, string, []string) mcphttp.CapabilityGitHost {
	return mcphttp.NewNeutralCapabilityGitHost()
}
