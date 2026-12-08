package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"otto/internal/insightsarchive"
	"otto/internal/spa"
)

const (
	envInsightsStatusWorker = "OTTO_ENABLE_INSTALLED_INSIGHTS_STATUS"
	insightsStatusWorkerSHA = "5e212fff6c721625d06be6ea7b0d8e55a166649eb9d1b0bd6477496786b43727"
	insightsStatusFrame     = 512 * 1024
	insightsStatusTimeout   = 250 * time.Millisecond
)

const envInsightsLatestWorker = "OTTO_ENABLE_INSTALLED_INSIGHTS_LATEST"

func installedInsightsStatusReader(packages *spa.FirstPartyPluginUI, lookup func(string) (string, bool), tempDir string) insightsarchive.SavedReportReader {
	call := installedInsightsArchiveCall[insightsarchive.ReportStatus](packages, lookup, tempDir, envInsightsStatusWorker, insightsStatusFrame)
	if call == nil {
		return nil
	}
	return func(ctx context.Context, dir, key string) (insightsarchive.ReportStatus, bool) {
		return call(ctx, map[string]any{"operation": "report_status", "dir": dir, "key": key, "summary": true})
	}
}

func installedInsightsLatestReader(packages *spa.FirstPartyPluginUI, lookup func(string) (string, bool), tempDir string) insightsarchive.LatestReportsReader {
	call := installedInsightsArchiveCall[[]insightsarchive.ReportView](packages, lookup, tempDir, envInsightsLatestWorker, 3*insightsStatusFrame)
	if call == nil {
		return nil
	}
	return func(ctx context.Context, dir string) ([]insightsarchive.ReportView, bool) {
		return call(ctx, map[string]any{"operation": "reports", "dir": dir, "latest": true, "summaries": true})
	}
}

func installedInsightsArchiveCall[T any](packages *spa.FirstPartyPluginUI, lookup func(string) (string, bool), tempDir, toggle string, frameLimit int) func(context.Context, map[string]any) (T, bool) {
	if packages == nil || lookup == nil || !filepath.IsAbs(tempDir) {
		return nil
	}
	if enabled, ok := lookup(toggle); !ok || enabled != "1" {
		return nil
	}
	permit := make(chan struct{}, 1)
	return func(ctx context.Context, input map[string]any) (T, bool) {
		var zero T
		if ctx.Err() != nil {
			return zero, false
		}
		select {
		case permit <- struct{}{}:
			defer func() { <-permit }()
		default:
			return zero, false
		}
		selected, ok := packages.ResolveActive("insights")
		if !ok || selected.Worker.SHA256 != insightsStatusWorkerSHA || selected.Worker.Path == "" {
			return zero, false
		}
		report, ok := runInsightsArchiveWorker[T](ctx, tempDir, selected.Worker, input, frameLimit)
		if !ok {
			return zero, false
		}
		current, ok := packages.ResolveActive("insights")
		return report, ok && current.Worker == selected.Worker && ctx.Err() == nil
	}
}

func runInsightsArchiveWorker[T any](ctx context.Context, tempDir string, worker spa.VerifiedFirstPartyWorker, input map[string]any, frameLimit int) (T, bool) {
	var zero T
	frame, err := json.Marshal(map[string]any{"version": 1, "input": input})
	if err != nil || len(frame)+1 > frameLimit {
		return zero, false
	}
	ctx, cancel := context.WithTimeout(ctx, insightsStatusTimeout)
	defer cancel()
	scratch, err := os.MkdirTemp(tempDir, "otto-insights-status-")
	if err != nil {
		return zero, false
	}
	defer os.RemoveAll(scratch)
	executable := filepath.Join(scratch, "worker")
	if err := copyVerifiedSavedPlanner(worker, executable); err != nil {
		return zero, false
	}
	cmd := exec.CommandContext(ctx, executable)
	cmd.Dir = scratch
	cmd.Env = []string{"HOME=" + scratch, "TMPDIR=" + scratch, "LANG=C", "LC_ALL=C"}
	cmd.Stdin = bytes.NewReader(append(frame, '\n'))
	cmd.WaitDelay = 100 * time.Millisecond
	output := insightsArchiveOutput{limit: frameLimit}
	cmd.Stdout = &output
	if err := cmd.Run(); err != nil || ctx.Err() != nil {
		return zero, false
	}
	var reply struct {
		Version int    `json:"version"`
		Output  *T     `json:"output"`
		Error   string `json:"error"`
	}
	// Only fields of the selected host response type are decoded.
	// Completion/run IDs and other worker-private metadata stay out of HTTP.
	if json.Unmarshal(output.Bytes(), &reply) != nil || reply.Version != 1 || reply.Error != "" || reply.Output == nil {
		return zero, false
	}
	return *reply.Output, true
}

type insightsArchiveOutput struct {
	bytes.Buffer
	limit int
}

func (b *insightsArchiveOutput) Write(p []byte) (int, error) {
	if len(p) > b.limit-b.Len() {
		return 0, errors.New("insights archive worker reply exceeds bound")
	}
	return b.Buffer.Write(p)
}
