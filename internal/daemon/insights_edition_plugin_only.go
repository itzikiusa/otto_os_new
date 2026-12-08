//go:build otto_insights_plugin_only

package daemon

import (
	"context"
	"errors"

	"otto/internal/events"
	"otto/internal/insightsroute"
	"otto/internal/sessionmanager"
)

const builtinInsightsEditionDisabled = true

func composeBuiltinInsights(context.Context, insightsroute.Options, *sessionmanager.Manager, *events.Bus, insightsHostOptions) (insightsService, insightsHTTPHandler, error) {
	return nil, nil, errors.New("built-in Insights runtime is excluded by the build edition")
}
