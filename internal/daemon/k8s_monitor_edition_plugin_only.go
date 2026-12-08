//go:build otto_k8s_monitor_plugin_only

package daemon

import (
	"otto/internal/k8s"
	"otto/internal/k8shttp"
)

const builtinK8sMonitorEditionDisabled = true

func composeK8sMonitoring(o k8sMonitorOptions) (k8sMonitorRoutes, error) {
	unavailable, err := k8shttp.NewUnavailableMonitor(o.Registry.Options, k8s.MonitorEventReader{Store: o.Registry.Store, Sink: o.Engine, Prepare: o.PrepareEventProjection, RequireProjection: true})
	if err != nil {
		return k8sMonitorRoutes{}, err
	}
	return k8sMonitorRoutes{flights: &k8s.ReadFlights{}, cluster: unavailable, fleet: unavailable}, nil
}
