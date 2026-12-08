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

	"otto/internal/spa"
	"otto/internal/usage"
	"otto/internal/usage/reportmodel"
)

const (
	envUsageReportWorker = "OTTO_ENABLE_INSTALLED_USAGE_REPORT"
	// The RC.19 worker's report operation is the one qualified for this
	// adapter. Other versions keep the original reducer pending parity.
	usageReportWorkerSHA   = "959002af5cdb3a419386259c455c9d4f63b8017f8f74ecb96a0b94c87a819942"
	usageReportWorkerFrame = 4 * 1024 * 1024
	usageReportWorkerLimit = 250 * time.Millisecond
)

func installedUsageReportRollup(packages *spa.FirstPartyPluginUI, lookup func(string) (string, bool), tempDir string) usage.ReportRollupFunc {
	return installedUsageReportRollupWithLimit(packages, lookup, tempDir, usageReportWorkerLimit)
}

func installedUsageReportRollupWithLimit(packages *spa.FirstPartyPluginUI, lookup func(string) (string, bool), tempDir string, limit time.Duration) usage.ReportRollupFunc {
	if packages == nil || lookup == nil || !filepath.IsAbs(tempDir) {
		return nil
	}
	if enabled, ok := lookup(envUsageReportWorker); !ok || enabled != "1" {
		return nil
	}
	permit := make(chan struct{}, 1)
	return func(ctx context.Context, rows []reportmodel.DayModelRow, include bool) (usage.ReportProjection, bool) {
		if ctx.Err() != nil {
			return usage.ReportProjection{}, false
		}
		select {
		case permit <- struct{}{}:
			defer func() { <-permit }()
		default:
			return usage.ReportProjection{}, false
		}
		selected, ok := packages.ResolveActive("usage")
		if !ok || selected.Worker.SHA256 != usageReportWorkerSHA || selected.Worker.Path == "" {
			return usage.ReportProjection{}, false
		}
		report, ok := runUsageReportWorker(ctx, tempDir, selected.Worker, rows, include, limit)
		if !ok {
			return usage.ReportProjection{}, false
		}
		current, ok := packages.ResolveActive("usage")
		return report, ok && current.Worker == selected.Worker && ctx.Err() == nil
	}
}

func runUsageReportWorker(ctx context.Context, tempDir string, worker spa.VerifiedFirstPartyWorker, rows []reportmodel.DayModelRow, include bool, limit time.Duration) (usage.ReportProjection, bool) {
	var request struct {
		Version int `json:"version"`
		Input   struct {
			Operation   string                    `json:"operation"`
			Groups      []reportmodel.DayModelRow `json:"grouped"`
			DailyModels bool                      `json:"daily_models"`
		} `json:"input"`
	}
	request.Version = 1
	request.Input.Operation = "report"
	request.Input.Groups = rows
	request.Input.DailyModels = include
	frame, err := json.Marshal(request)
	if err != nil || len(frame)+1 > usageReportWorkerFrame {
		return usage.ReportProjection{}, false
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	dir, err := os.MkdirTemp(tempDir, "otto-usage-report-")
	if err != nil {
		return usage.ReportProjection{}, false
	}
	defer os.RemoveAll(dir)
	executable := filepath.Join(dir, "worker")
	// Reuse the host's verified copy stage so replacing an installed path
	// cannot swap the executable between selection and process start.
	if err := copyVerifiedSavedPlanner(worker, executable); err != nil {
		return usage.ReportProjection{}, false
	}
	cmd := exec.CommandContext(ctx, executable)
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + dir, "TMPDIR=" + dir, "LANG=C", "LC_ALL=C"}
	cmd.Stdin = bytes.NewReader(append(frame, '\n'))
	cmd.WaitDelay = 100 * time.Millisecond
	var output usageReportReply
	cmd.Stdout = &output
	if err := cmd.Run(); err != nil || ctx.Err() != nil {
		return usage.ReportProjection{}, false
	}
	var response struct {
		Version int                     `json:"version"`
		Output  *usage.ReportProjection `json:"output"`
		Error   string                  `json:"error"`
	}
	if json.Unmarshal(output.Bytes(), &response) != nil || response.Version != 1 || response.Error != "" || response.Output == nil {
		return usage.ReportProjection{}, false
	}
	report := *response.Output
	expectedCells := 0
	if include {
		expectedCells = len(rows)
	}
	if len(report.Daily) == 0 || len(report.Monthly) == 0 || len(report.Models) == 0 ||
		report.DailyModels == nil || len(report.DailyModels) != expectedCells {
		return usage.ReportProjection{}, false
	}
	return report, true
}

type usageReportReply struct{ bytes.Buffer }

func (b *usageReportReply) Write(p []byte) (int, error) {
	if len(p) > usageReportWorkerFrame-b.Len() {
		return 0, errors.New("usage report worker reply exceeds bound")
	}
	return b.Buffer.Write(p)
}
