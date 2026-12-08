//go:build otto_containers_installed_only

package daemon

import (
	"context"

	"otto/internal/core"
)

const containersInstalledOnly = true

func readBuiltinContainerNetworks(context.Context, string) (containerNetworksResponse, error) {
	return containerNetworksResponse{}, unavailableContainerWorker()
}

func readBuiltinContainerList(context.Context, string, bool) (containerListResponse, error) {
	return containerListResponse{}, unavailableContainerWorker()
}

func readBuiltinContainerStats(context.Context, string, string) (containerStatsResponse, error) {
	return containerStatsResponse{}, unavailableContainerWorker()
}

func readBuiltinContainerLogs(context.Context, containerReadInput) (containerLogsResponse, error) {
	return containerLogsResponse{}, unavailableContainerWorker()
}

func unavailableContainerWorker() error {
	return core.Error{Kind: core.Upstream, Detail: "The installed Containers worker is unavailable."}
}
