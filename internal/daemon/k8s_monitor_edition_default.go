//go:build !otto_k8s_monitor_plugin_only

package daemon

import (
	"context"

	"otto/internal/k8s"
	"otto/internal/k8s/monitor"
	"otto/internal/k8shttp"
)

const builtinK8sMonitorEditionDisabled = false

func composeK8sMonitoring(o k8sMonitorOptions) (k8sMonitorRoutes, error) {
	cache := monitor.NewDashboardCache()
	latest := monitor.NewLatestSnapshots()
	store, clusters := o.Registry.Store, o.Registry.Clusters
	collector, err := monitor.NewCollector(monitor.CollectorOptions{Store: store, Factory: clusters, Sink: o.Engine, Events: o.Events, Cache: cache, Counters: monitor.NewCounterState(), Latest: latest, ProxyOptions: o.Proxy, Warn: o.Warn})
	if err != nil {
		return k8sMonitorRoutes{}, err
	}
	dashboard, err := monitor.NewDashboardService(monitor.DashboardOptions{Store: store, Factory: clusters, Sink: o.Engine, Cache: cache, Latest: latest, Collector: collector, PrepareEventProjection: o.PrepareEventProjection, ForwardOptions: k8s.ForwardOptions{Environment: o.Environment}})
	if err != nil {
		return k8sMonitorRoutes{}, err
	}
	fleet, err := monitor.NewFleetService(monitor.FleetOptions{Store: store, Sink: o.Engine, Cache: cache})
	if err != nil {
		return k8sMonitorRoutes{}, err
	}
	clusterHandler, err := k8shttp.NewMonitor(k8shttp.MonitorOptions{Options: o.Registry.Options, Dashboard: dashboard})
	if err != nil {
		return k8sMonitorRoutes{}, err
	}
	fleetHandler, err := k8shttp.NewFleet(k8shttp.FleetOptions{Options: o.Registry.Options, Fleet: fleet})
	if err != nil {
		return k8sMonitorRoutes{}, err
	}
	start := func(ctx context.Context) (k8sMonitorSupervisor, error) {
		supervisor, err := monitor.StartSupervisor(ctx, monitor.SupervisorOptions{Repo: k8s.NewMonitorRepo(store), Events: o.Events, Runner: collector, Warn: o.Warn})
		if err != nil {
			return nil, err
		}
		return supervisor, nil
	}
	return k8sMonitorRoutes{flights: cache, cluster: clusterHandler, fleet: fleetHandler, start: start}, nil
}
