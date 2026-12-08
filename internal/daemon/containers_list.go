package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"

	"otto/internal/httpjson"
)

const containerListRoute = "/api/v1/containers"

func containerListAll(w http.ResponseWriter, r *http.Request) (bool, bool) {
	all, seen := true, false
	for _, pair := range strings.Split(r.URL.RawQuery, "&") {
		name, value, _ := strings.Cut(pair, "=")
		key, _ := url.QueryUnescape(name)
		if key != "all" {
			continue
		}
		if seen {
			httpjson.Text(w, http.StatusBadRequest, "Failed to deserialize query string: duplicate field `all`")
			return false, false
		}
		decoded, err := url.QueryUnescape(value)
		if err != nil || (decoded != "true" && decoded != "false") {
			httpjson.Text(w, http.StatusBadRequest, "Failed to deserialize query string: all: provided string was not `true` or `false`")
			return false, false
		}
		all, seen = decoded == "true", true
	}
	return all, true
}

func (h *containerInventory) listContainers(ctx context.Context, socket string, all bool) (containerListResponse, error) {
	var selected containerListResponse
	output := h.worker.read(ctx, containerReadInput{Operation: "list", Socket: socket, All: &all})
	if json.Unmarshal(output, &selected) == nil && selected.Containers != nil && selected.Stacks != nil {
		return selected, nil
	}

	return readBuiltinContainerList(ctx, socket, all)
}

type containerListPort struct {
	IP          string  `json:"ip,omitempty"`
	PrivatePort uint16  `json:"private_port"`
	PublicPort  *uint16 `json:"public_port,omitempty"`
	Protocol    string  `json:"protocol"`
	URL         string  `json:"url,omitempty"`
}

type containerListRow struct {
	ID             string              `json:"id"`
	ShortID        string              `json:"short_id"`
	Name           string              `json:"name"`
	Image          string              `json:"image"`
	ImageID        string              `json:"image_id"`
	Command        string              `json:"command"`
	Created        int64               `json:"created"`
	State          string              `json:"state"`
	Status         string              `json:"status"`
	Health         string              `json:"health,omitempty"`
	ComposeProject *string             `json:"compose_project,omitempty"`
	ComposeService *string             `json:"compose_service,omitempty"`
	Ports          []containerListPort `json:"ports"`
	Labels         map[string]string   `json:"labels"`
	Networks       []string            `json:"networks"`
	MountsCount    int                 `json:"mounts_count"`
}

type containerListStack struct {
	Project      string   `json:"project"`
	WorkingDir   *string  `json:"working_dir,omitempty"`
	ConfigFiles  *string  `json:"config_files,omitempty"`
	Running      int      `json:"running"`
	Total        int      `json:"total"`
	ContainerIDs []string `json:"container_ids"`
}

type containerListResponse struct {
	Containers []containerListRow   `json:"containers"`
	Stacks     []containerListStack `json:"stacks"`
	Truncated  bool                 `json:"truncated"`
}
