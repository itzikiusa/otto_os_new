//go:build !otto_git_plugin_only || (!darwin && !linux)

package daemon

import (
	"context"
	"net/http"

	"otto/internal/auth"
	"otto/internal/spa"
	"otto/internal/state"
)

func dispatchInstalledGitReads(_ context.Context, next http.Handler, _ *state.Store, _ *auth.Repo, _ authRoutePolicy, _ *spa.FirstPartyPluginUI) (http.Handler, func()) {
	return next, nil
}
