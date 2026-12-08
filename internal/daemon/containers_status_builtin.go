//go:build !otto_containers_installed_only

package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"time"
	"unicode/utf8"
)

func (h *containerInventory) readContainerStatus(ctx context.Context, name, socket string) (containerStatusResponse, error) {
	result := containerStatusBase(name, socket, h.dockerCLIHome, h.dockerCLIPath)
	if socket == "" {
		result.Error = "no local Docker socket is selected"
		return result, nil
	}

	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	version := make(chan map[string]any, 1)
	go func() {
		fields, _ := readContainerStatusObject(ctx, socket, "/v1.47/version")
		version <- fields
	}()
	info, err := readContainerStatusObject(ctx, socket, "/v1.47/info")
	reportedVersion := <-version
	if err != nil {
		result.Error = err.Error()
		return result, nil
	}

	return projectContainerStatus(result, info, reportedVersion), nil
}

func readContainerStatusObject(ctx context.Context, socket, path string) (map[string]any, error) {
	body, truncated, err := readDockerInventory(ctx, socket, path)
	if err != nil {
		return nil, err
	}
	if truncated || !utf8.Valid(body) || !json.Valid(body) {
		if path == "/v1.47/info" {
			return nil, errors.New("parse Docker /info JSON: invalid JSON")
		}
		return nil, errors.New("invalid Docker version JSON")
	}
	value, err := decodeContainerStatusJSON(body)
	fields, _ := value.(map[string]any)
	return fields, err
}
