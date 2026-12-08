package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"unicode/utf8"

	"otto/internal/core"
	"otto/internal/serdejson"
)

const containerStatsRoute = "/api/v1/containers/:container_id/stats"

func containerReadID(path, suffix string) (string, error) {
	raw, ok := strings.CutPrefix(path, containerListRoute+"/")
	if !ok {
		return "", core.Error{Kind: core.NotFound, Detail: "no such route: " + path}
	}
	segment, ok := strings.CutSuffix(raw, suffix)
	if !ok || strings.Contains(segment, "/") {
		return "", core.Error{Kind: core.NotFound, Detail: "no such route: " + path}
	}
	id, err := url.PathUnescape(segment)
	if err != nil || !utf8.ValidString(id) {
		return "", core.Error{Kind: core.Invalid, Detail: "invalid container id encoding"}
	}
	check := strings.TrimSpace(id)
	switch {
	case check == "" || len(check) > 256:
		return "", core.Error{Kind: core.Invalid, Detail: "container id is empty or too long"}
	case strings.HasPrefix(check, "-") || strings.ContainsAny(check, "/\\") || strings.Contains(check, ".."):
		return "", core.Error{Kind: core.Invalid, Detail: "invalid container id: `" + check + "`"}
	}
	for _, c := range check {
		if !('a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || strings.ContainsRune("_-.:", c)) {
			return "", core.Error{Kind: core.Invalid, Detail: "container id contains disallowed characters"}
		}
	}
	return id, nil
}

func (h *containerInventory) containerStats(ctx context.Context, socket, id string) (containerStatsResponse, error) {
	// The installed worker accepts the untrimmed ID only if the source
	// preview would dispatch it. Native Docker receives any valid original ID.
	if strings.TrimSpace(id) == id {
		output := h.worker.read(ctx, containerReadInput{Operation: "stats", Socket: socket, ID: id})
		if selected, ok := verifiedContainerStats(output, id); ok {
			return selected, nil
		}
	}
	return readBuiltinContainerStats(ctx, socket, id)
}

func verifiedContainerStats(body json.RawMessage, id string) (containerStatsResponse, bool) {
	fields, ok := uniqueSavedPlanObject(body)
	if !ok {
		return containerStatsResponse{}, false
	}
	for _, key := range []string{"container_id", "read_at", "cpu_percent", "memory_usage_bytes",
		"memory_limit_bytes", "memory_percent", "net_rx_bytes", "net_tx_bytes", "block_read_bytes",
		"block_write_bytes", "pids"} {
		value := fields[key]
		if len(value) == 0 || bytes.Equal(value, []byte("null")) {
			return containerStatsResponse{}, false
		}
	}
	var stats containerStatsResponse
	err := json.Unmarshal(body, &stats)
	return stats, err == nil && stats.ContainerID == id
}

type containerStatsFloat float64

func (f containerStatsFloat) MarshalJSON() ([]byte, error) {
	return serdejson.MarshalFloat64(float64(f)), nil
}

type containerStatsResponse struct {
	ContainerID      string              `json:"container_id"`
	ReadAt           string              `json:"read_at"`
	CPUPercent       containerStatsFloat `json:"cpu_percent"`
	MemoryUsageBytes uint64              `json:"memory_usage_bytes"`
	MemoryLimitBytes uint64              `json:"memory_limit_bytes"`
	MemoryPercent    containerStatsFloat `json:"memory_percent"`
	NetRXBytes       uint64              `json:"net_rx_bytes"`
	NetTXBytes       uint64              `json:"net_tx_bytes"`
	BlockReadBytes   uint64              `json:"block_read_bytes"`
	BlockWriteBytes  uint64              `json:"block_write_bytes"`
	PIDs             uint64              `json:"pids"`
}
