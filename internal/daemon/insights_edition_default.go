//go:build !otto_insights_plugin_only

package daemon

import (
	"context"
	"errors"

	"otto/internal/events"
	"otto/internal/insights"
	"otto/internal/insightsroute"
	"otto/internal/sessionmanager"
)

const builtinInsightsEditionDisabled = false

func composeBuiltinInsights(ctx context.Context, admission insightsroute.Options, manager *sessionmanager.Manager, bus *events.Bus, o insightsHostOptions) (insightsService, insightsHTTPHandler, error) {
	service, err := insights.NewService(ctx, insights.Options{
		Store: admission.Store, Events: bus, Library: o.Library, Manager: manager, Providers: o.Providers, Home: o.Home,
	})
	if err != nil {
		return nil, nil, err
	}
	h, err := insights.NewHTTP(insights.HTTPOptions{
		Service: service, ReadSavedReport: o.ReadSavedReport, ReadLatestReports: o.ReadLatestReports, Resolve: admission.Resolve, Guard: admission.Guard,
	})
	if err != nil {
		return service, nil, err
	}
	handler, ok := h.(insightsHTTPHandler)
	if !ok {
		return service, nil, errors.New("Insights HTTP lacks source route matching")
	}
	return service, handler, nil
}
