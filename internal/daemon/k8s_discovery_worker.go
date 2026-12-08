package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"time"

	"otto/internal/k8s"
	"otto/internal/spa"
	"otto/internal/telemetry"
)

const k8sDiscoveryWorkerSwitch = "OTTO_ENABLE_K8S_CONTEXT_WORKER"
const k8sDiscoveryWorkerFrame = 32 * 1024

type k8sProjectionAttempt func(context.Context) (context.Context, context.CancelFunc)

func beginK8sProjectionAttempt(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, 200*time.Millisecond)
}

func selectedK8sDiscoveryProjector(packages *spa.FirstPartyPluginUI, tempDir string, beginAttempt k8sProjectionAttempt) k8s.DiscoveryProjector {
	if packages == nil {
		return nil
	}
	permit := make(chan struct{}, 1)
	return func(ctx context.Context, facts k8s.DiscoveryFacts) ([]k8s.DiscoveryLink, bool) {
		var request struct {
			Version int `json:"version"`
			Input   struct {
				Operation string             `json:"operation"`
				Discovery k8s.DiscoveryFacts `json:"context_discovery"`
			} `json:"input"`
		}
		request.Version = 1
		request.Input.Operation = "discover_contexts"
		request.Input.Discovery = facts
		wire, err := json.Marshal(request)
		if err != nil || len(wire)+1 > k8sDiscoveryWorkerFrame || ctx.Err() != nil {
			return nil, false
		}
		select {
		case permit <- struct{}{}:
			defer func() { <-permit }()
		default:
			return nil, false
		}
		ctx, cancel := beginAttempt(ctx)
		defer cancel()
		selected, ok := packages.ResolveActive("kubernetes")
		if !ok || selected.Worker.Path == "" || ctx.Err() != nil {
			return nil, false
		}
		links, err := telemetry.MeasureResult(ctx, "plugin.kubernetes.discover_contexts", func(ctx context.Context) ([]k8s.DiscoveryLink, error) {
			reply, err := callSelectedSavedPlanner(ctx, tempDir, selected.Worker, append(wire, '\n'))
			if err != nil {
				return nil, err
			}
			current, active := packages.ResolveActive("kubernetes")
			if !active || current.Version != selected.Version || current.Worker != selected.Worker || ctx.Err() != nil {
				return nil, errors.New("Kubernetes discovery package changed")
			}
			links, valid := decodeK8sDiscoveryLinks(reply, len(facts.Contexts))
			if !valid {
				return nil, errors.New("Kubernetes worker declined context discovery")
			}
			return links, nil
		})
		return links, err == nil
	}
}

func decodeK8sDiscoveryLinks(reply []byte, want int) ([]k8s.DiscoveryLink, bool) {
	if len(reply) == 0 || len(reply) > k8sDiscoveryWorkerFrame || reply[len(reply)-1] != '\n' ||
		bytes.ContainsAny(reply[:len(reply)-1], "\r\n") {
		return nil, false
	}
	envelope, ok := uniqueSavedPlanObject(reply[:len(reply)-1])
	if !ok || len(envelope) != 2 || string(envelope["version"]) != "1" {
		return nil, false
	}
	var rows []json.RawMessage
	if json.Unmarshal(envelope["output"], &rows) != nil || rows == nil || len(rows) != want {
		return nil, false
	}
	links := make([]k8s.DiscoveryLink, len(rows))
	for i, raw := range rows {
		row, ok := uniqueSavedPlanObject(raw)
		if !ok || len(row) != 2 || (string(row["current"]) != "true" && string(row["current"]) != "false") ||
			row["server_index"] == nil || string(row["server_index"]) == "null" ||
			json.Unmarshal(raw, &links[i]) != nil {
			return nil, false
		}
	}
	return links, true
}
