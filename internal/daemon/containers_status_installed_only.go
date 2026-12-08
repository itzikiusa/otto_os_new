//go:build otto_containers_installed_only

package daemon

import (
	"context"
	"encoding/json"
)

func (h *containerInventory) readContainerStatus(ctx context.Context, name, socket string) (containerStatusResponse, error) {
	if socket == "" {
		result := containerStatusBase(name, socket, h.dockerCLIHome, h.dockerCLIPath)
		result.Error = "no local Docker socket is selected"
		return result, nil
	}

	reply := h.worker.read(ctx, containerReadInput{Operation: "status", Socket: socket})
	fields, ok := uniqueSavedPlanObject(reply)
	if !ok {
		return containerStatusResponse{}, unavailableContainerWorker()
	}
	result := containerStatusBase(name, socket, h.dockerCLIHome, h.dockerCLIPath)
	if offline, has := fields["offline"]; has {
		var kind string
		if len(fields) != 1 || json.Unmarshal(offline, &kind) != nil {
			return containerStatusResponse{}, unavailableContainerWorker()
		}
		switch kind {
		case "unavailable":
			result.Error = "Docker Engine unavailable"
		case "invalid_info":
			result.Error = "parse Docker /info JSON: invalid JSON"
		default:
			return containerStatusResponse{}, unavailableContainerWorker()
		}
		return result, nil
	}

	info, ok := installedContainerStatusObject(fields["info"])
	if !ok {
		return containerStatusResponse{}, unavailableContainerWorker()
	}
	var version map[string]any
	expectedFields := 1
	if raw, has := fields["version"]; has {
		version, ok = installedContainerStatusObject(raw)
		if !ok {
			return containerStatusResponse{}, unavailableContainerWorker()
		}
		expectedFields++
	}
	if len(fields) != expectedFields {
		return containerStatusResponse{}, unavailableContainerWorker()
	}
	return projectContainerStatus(result, info, version), nil
}

func installedContainerStatusObject(raw json.RawMessage) (map[string]any, bool) {
	if _, ok := uniqueSavedPlanObject(raw); !ok {
		return nil, false
	}
	value, err := decodeContainerStatusJSON(raw)
	fields, ok := value.(map[string]any)
	return fields, ok && err == nil
}
