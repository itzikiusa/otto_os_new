//go:build !otto_k8s_monitor_plugin_only

package k8shttp

import "net/http"

func selectedMonitoringRouteHandlers() (monitor, fleet http.Handler) {
	return &monitorHandler{}, &fleetHandler{}
}
