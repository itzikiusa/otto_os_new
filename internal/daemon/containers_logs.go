package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"otto/internal/core"
	"otto/internal/httpjson"
)

const containerLogsRoute = "/api/v1/containers/:container_id/logs"

func containerLogsInput(w http.ResponseWriter, r *http.Request, id string) (containerReadInput, error) {
	input := containerReadInput{Operation: "logs", ID: id}
	seen := make(map[string]bool, 3)
	queryError := func(message string) (containerReadInput, error) {
		httpjson.Text(w, http.StatusBadRequest, "Failed to deserialize query string: "+message)
		return containerReadInput{}, nil
	}
	for _, pair := range strings.Split(r.URL.RawQuery, "&") {
		name, raw, _ := strings.Cut(pair, "=")
		key, _ := url.QueryUnescape(name)
		if key != "tail" && key != "since" && key != "timestamps" {
			continue
		}
		if seen[key] {
			return queryError("duplicate field `" + key + "`")
		}
		seen[key] = true
		value, err := url.QueryUnescape(raw)
		if err != nil {
			value = raw
		}
		switch key {
		case "tail":
			number, err := strconv.ParseUint(strings.TrimPrefix(value, "+"), 10, 32)
			if err != nil {
				return queryError(containerLogsNumberError(key, value, err))
			}
			tail := uint32(number)
			input.Tail = &tail
		case "since":
			since, err := strconv.ParseInt(value, 10, 64)
			if err != nil {
				return queryError(containerLogsNumberError(key, value, err))
			}
			input.Since = &since
		case "timestamps":
			if value != "true" && value != "false" {
				return queryError("timestamps: provided string was not `true` or `false`")
			}
			input.Timestamps = value == "true"
		}
	}
	if input.Since != nil && *input.Since < 0 {
		return containerReadInput{}, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("since timestamp must be non-negative, got %d", *input.Since)}
	}
	return input, nil
}

func containerLogsNumberError(key, value string, err error) string {
	detail := "invalid digit found in string"
	if value == "" {
		detail = "cannot parse integer from empty string"
	} else if strings.Contains(err.Error(), "value out of range") {
		detail = "number too large to fit in target type"
		if key == "since" && strings.HasPrefix(value, "-") {
			detail = "number too small to fit in target type"
		}
	}
	return key + ": " + detail
}

func (h *containerInventory) containerLogs(ctx context.Context, input containerReadInput) (containerLogsResponse, error) {
	if strings.TrimSpace(input.ID) == input.ID {
		output := h.worker.read(ctx, input)
		var selected containerLogsResponse
		if json.Unmarshal(output, &selected) == nil && selected.ContainerID == input.ID && selected.Lines != nil {
			return selected, nil
		}
	}
	return readBuiltinContainerLogs(ctx, input)
}

type containerLogLine struct {
	Stream    string `json:"stream"`
	Timestamp string `json:"timestamp,omitempty"`
	Text      string `json:"text"`
}

type containerLogsResponse struct {
	ContainerID     string             `json:"container_id"`
	Lines           []containerLogLine `json:"lines"`
	Truncated       bool               `json:"truncated"`
	NextSince       *int64             `json:"next_since,omitempty"`
	BoundaryUnknown bool               `json:"boundary_unknown"`
}
