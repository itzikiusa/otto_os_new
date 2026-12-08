package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	"otto/internal/k8s"
	"otto/internal/spa"
	"otto/internal/telemetry"
)

const k8sMonitorEventWorkerSwitch = "OTTO_ENABLE_K8S_MONITOR_EVENT_WORKER"
const k8sMonitorEventSpan = "plugin.kubernetes.monitor_event_details"

type monitorEventWorkerRequest struct {
	Version int `json:"version"`
	Input   struct {
		Operation string   `json:"operation"`
		Details   []string `json:"event_details"`
	} `json:"input"`
}

func selectedK8sMonitorEventProjector(packages *spa.FirstPartyPluginUI, tempDir string, beginAttempt k8sProjectionAttempt) k8s.PrepareMonitorEventProjection {
	if packages == nil {
		return nil
	}
	slot := make(chan struct{}, 1)
	return func(ctx context.Context) k8s.MonitorEventProjection {
		if ctx.Err() != nil {
			return nil
		}
		selected, ok := packages.ResolveActive("kubernetes")
		if !ok || selected.Worker.Path == "" {
			return nil
		}
		return func(ctx context.Context, details []string, required bool) ([]any, bool) {
			return projectSelectedK8sMonitorEvents(ctx, packages, selected, tempDir, slot, details, required, beginAttempt)
		}
	}
}

func projectSelectedK8sMonitorEvents(ctx context.Context, packages *spa.FirstPartyPluginUI, selected *spa.VerifiedActivePluginUI, tempDir string, slot chan struct{}, details []string, required bool, beginAttempt k8sProjectionAttempt) ([]any, bool) {
	var request monitorEventWorkerRequest
	request.Version = 1
	request.Input.Operation = "monitor_event_details"
	request.Input.Details = details
	var wire []byte
	var err error
	if monitorEventDetailsFit(details) {
		wire, err = json.Marshal(request)
		if err != nil {
			return nil, false
		}
	}
	probe := len(wire) == 0 || len(wire)+1 > savedCodexPlanLimit
	if probe {
		if !required {
			return nil, false
		}
		// An empty operation proves this verified worker understands the read
		// before using the host decoder for a batch larger than the frame.
		request.Input.Details = []string{}
		wire, err = json.Marshal(request)
		if err != nil {
			return nil, false
		}
	}
	if ctx.Err() != nil {
		return nil, false
	}
	select {
	case slot <- struct{}{}:
		defer func() { <-slot }()
	default:
		return nil, false
	}
	samePackage := func() bool {
		current, ok := packages.ResolveActive("kubernetes")
		// ResolveActive retains this receipt only while the marker bytes and
		// the stamped descriptor, manifest and executable all stay current.
		return ok && current == selected
	}
	ctx, cancel := beginAttempt(ctx)
	defer cancel()
	if !samePackage() || ctx.Err() != nil {
		return nil, false
	}

	values, err := telemetry.MeasureResult(ctx, k8sMonitorEventSpan, func(ctx context.Context) ([]any, error) {
		reply, err := callSelectedSavedPlanner(ctx, tempDir, selected.Worker, append(wire, '\n'))
		if err != nil {
			return nil, err
		}
		if !samePackage() || ctx.Err() != nil {
			return nil, errors.New("Kubernetes monitor worker selection changed")
		}
		values, supported := decodeMonitorEventWorkerReply(reply, len(request.Input.Details))
		if !supported || probe && values == nil {
			return nil, errors.New("Kubernetes worker did not support monitor event details")
		}
		return values, nil
	})
	if err != nil {
		return nil, false
	}
	if probe {
		return nil, true
	}
	return values, true
}

func monitorEventDetailsFit(details []string) bool {
	if len(details) > 1000 {
		return false
	}
	size := 0
	for _, detail := range details {
		if len(detail) >= savedCodexPlanLimit-size {
			return false
		}
		size += len(detail)
	}
	return true
}

func decodeMonitorEventWorkerReply(frame []byte, count int) ([]any, bool) {
	if len(frame) == 0 || len(frame) > savedCodexPlanLimit || frame[len(frame)-1] != '\n' {
		return nil, false
	}
	content := frame[:len(frame)-1]
	if bytes.ContainsAny(content, "\r\n") {
		return nil, false
	}
	envelope, ok := uniqueSavedPlanObject(content)
	if !ok || len(envelope) != 2 || string(envelope["version"]) != "1" {
		return nil, false
	}
	if string(envelope["error"]) == `"unsupported Kubernetes monitor event detail batch"` {
		return nil, true
	}
	var output []json.RawMessage
	if json.Unmarshal(envelope["output"], &output) != nil || output == nil || len(output) != count {
		return nil, false
	}
	values := make([]any, len(output))
	for i, raw := range output {
		value, err := k8s.DecodeMonitorValue(raw)
		if err != nil {
			return nil, false
		}
		values[i] = value
	}
	return values, true
}
