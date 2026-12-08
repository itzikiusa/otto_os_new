package automation

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"time"

	"otto/internal/cadence"
	"otto/internal/chronotime"
)

const maxCadenceTaskTickRows = 32

// CadenceTaskTickPlan is one per-task due/next decision returned by the
// installed personal-agents cadence worker's batch "plan" operation.
type CadenceTaskTickPlan struct {
	Due  bool             `json:"due"`
	Next *chronotime.Time `json:"next"`
}

// CadenceTickPlannerFunc evaluates a bounded batch (1..32) of enabled
// ScheduledTask rows through an optional verified installed worker. Returning
// an error or mismatched slice declines cleanly so ScheduledService.Tick falls
// back to native scheduledDue with zero admission or state drift.
type CadenceTickPlannerFunc func(ctx context.Context, tasks []ScheduledTask, now chronotime.Time) ([]CadenceTaskTickPlan, error)

type cadenceTickRow struct {
	Spec    json.RawMessage  `json:"spec"`
	Zone    string           `json:"zone"`
	Last    *chronotime.Time `json:"last,omitempty"`
	Armed   *chronotime.Time `json:"armed,omitempty"`
	Created *chronotime.Time `json:"created,omitempty"`
}

type cadenceTickWorkerRequest struct {
	Version int                    `json:"version"`
	Input   cadenceTickWorkerInput `json:"input"`
}

type cadenceTickWorkerInput struct {
	Op    string           `json:"op"`
	Now   chronotime.Time  `json:"now"`
	TZDB  string           `json:"tzdb"`
	Tasks []cadenceTickRow `json:"tasks"`
}

type cadenceTickWorkerResponse struct {
	Version int `json:"version"`
	Output  *struct {
		Value []CadenceTaskTickPlan `json:"value"`
	} `json:"output"`
	Error string `json:"error"`
}

func cadenceKindFromSpec(raw json.RawMessage) string {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return "interval"
	}
	var kind string
	if json.Unmarshal(m["cadence"], &kind) != nil || kind == "" {
		return "interval"
	}
	return kind
}

func tickForecastFrom(task ScheduledTask, last, armed *chronotime.Time, now chronotime.Time) chronotime.Time {
	if cadenceKindFromSpec(task.Schedule) == "interval" {
		if cursor := cadence.EffectiveCursor(task.Schedule, last, armed); cursor != nil {
			return *cursor
		}
	}
	return now
}

// NewProtocolCadenceTickPlanner builds a stateless batch tick planner backed
// by an injected worker_protocol=1 NDJSON transport. Only the six whitelisted
// schedule fields, timezone name, and timestamps cross the worker pipe; task
// prompts, destinations, credentials, names, and workspace IDs never leave the
// daemon.
func NewProtocolCadenceTickPlanner(exchange func(context.Context, []byte) ([]byte, error)) CadenceTickPlannerFunc {
	return func(ctx context.Context, tasks []ScheduledTask, now chronotime.Time) ([]CadenceTaskTickPlan, error) {
		if exchange == nil {
			return nil, errors.New("cadence tick worker exchange not configured")
		}
		if len(tasks) == 0 || len(tasks) > maxCadenceTaskTickRows {
			return nil, errors.New("cadence tick batch size out of bounds")
		}
		rows := make([]cadenceTickRow, 0, len(tasks))
		zones := make([]string, 0, len(tasks))
		lasts := make([]*chronotime.Time, 0, len(tasks))
		armeds := make([]*chronotime.Time, 0, len(tasks))
		for i := range tasks {
			task := tasks[i]
			zoneName := strings.TrimSpace(task.Timezone)
			if zoneName == "" {
				zoneName = "UTC"
			}
			last := parseTaskTime(task.LastRunAt)
			armed := parseTaskTime(task.ArmedAt)
			created := parseTaskTime(&task.CreatedAt)
			for _, ts := range []*chronotime.Time{&now, last, armed, created} {
				if ts != nil && !knownCadenceZoneRange(zoneName, *ts) {
					return nil, errors.New("cadence tick timestamp outside worker tz range")
				}
			}
			bounded, err := boundedCadenceSpec(task.Schedule)
			if err != nil {
				return nil, err
			}
			rows = append(rows, cadenceTickRow{
				Spec:    bounded,
				Zone:    zoneName,
				Last:    last,
				Armed:   armed,
				Created: created,
			})
			zones = append(zones, zoneName)
			lasts = append(lasts, last)
			armeds = append(armeds, armed)
		}
		frame, err := json.Marshal(cadenceTickWorkerRequest{
			Version: cadenceWorkerProtocolVersion,
			Input: cadenceTickWorkerInput{
				Op:    "plan",
				Now:   now,
				TZDB:  cadenceWorkerTZDBVersion,
				Tasks: rows,
			},
		})
		if err != nil {
			return nil, err
		}
		rawReply, err := exchange(ctx, append(frame, '\n'))
		if err != nil {
			return nil, err
		}
		var reply cadenceTickWorkerResponse
		if err := json.Unmarshal(rawReply, &reply); err != nil {
			return nil, err
		}
		if reply.Version != cadenceWorkerProtocolVersion || reply.Error != "" || reply.Output == nil || len(reply.Output.Value) != len(tasks) {
			return nil, errors.New("cadence tick worker declined batch plan")
		}
		for i, plan := range reply.Output.Value {
			if plan.Next != nil {
				if plan.Due || !knownCadenceZoneRange(zones[i], *plan.Next) {
					return nil, errors.New("cadence tick worker returned inconsistent next fire")
				}
				anchor := tickForecastFrom(tasks[i], lasts[i], armeds[i], now)
				if !plan.Next.After(anchor) {
					return nil, errors.New("cadence tick worker returned non-advancing next fire")
				}
			}
		}
		return reply.Output.Value, nil
	}
}

// NewValidatedPackageCadenceTickPlanner runs batch tick planning through the
// verified, SHA-256-checked, empty-env installed personal-agents worker.
func NewValidatedPackageCadenceTickPlanner(versionDir string, timeout time.Duration) CadenceTickPlannerFunc {
	return NewProtocolCadenceTickPlanner(func(ctx context.Context, frame []byte) ([]byte, error) {
		return runValidatedCadenceWorkerFrame(ctx, versionDir, timeout, frame)
	})
}

// NewToggledCadenceTickPlanner gates optional batch tick planning strictly
// behind an explicit opt-in toggle. When disabled or versionDir is missing,
// returns nil so ScheduledService.Tick executes native scheduledDue directly.
func NewToggledCadenceTickPlanner(enabled bool, versionDir string, timeout time.Duration) CadenceTickPlannerFunc {
	if !enabled {
		return nil
	}
	dir := strings.TrimSpace(versionDir)
	if dir == "" {
		return nil
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return nil
	}
	return NewValidatedPackageCadenceTickPlanner(dir, timeout)
}
