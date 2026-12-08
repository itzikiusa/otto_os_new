package personalagents

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"time"

	"otto/internal/chronotime"
	"otto/internal/personalagentsrepo"
)

const (
	proactiveWorkerProtocolVersion = 1
	maxProactiveBatchRows          = 32
	maxProactiveStandingGoals      = 20
)

// ProactivePlanInput carries the host's proactive autonomy config and recent
// 24-hour run count for one agent. Only runs_per_day, used, and timestamps of
// eligible goals cross the worker boundary; goal text, goal IDs, agent names,
// rules, and credentials stay strictly inside the host.
type ProactivePlanInput struct {
	Autonomy personalagentsrepo.AgentAutonomy
	Used     int64
}

// ProactivePlannerFunc selects at most one standing goal ID per agent in a
// bounded batch using an optional verified installed worker. Returning an error
// or mismatched slice declines cleanly so Engine.proactiveTick falls back
// transparently to native NextProactiveGoal.
type ProactivePlannerFunc func(ctx context.Context, inputs []ProactivePlanInput, now chronotime.Time) ([]*string, error)

type proactiveWorkerRow struct {
	RunsPerDay   uint32             `json:"runs_per_day"`
	Used         int64              `json:"used"`
	EligibleLast []*chronotime.Time `json:"eligible_last"`
}

type proactiveWorkerRequest struct {
	Version int                    `json:"version"`
	Input   proactiveWorkerPayload `json:"input"`
}

type proactiveWorkerPayload struct {
	Op        string               `json:"op"`
	Now       chronotime.Time      `json:"now"`
	Proactive []proactiveWorkerRow `json:"proactive"`
}

type proactiveWorkerResponse struct {
	Version int `json:"version"`
	Output  *struct {
		Value []*int `json:"value"`
	} `json:"output"`
	Error string `json:"error"`
}

func eligibleProactiveGoals(cfg personalagentsrepo.AgentAutonomy) []personalagentsrepo.StandingGoal {
	out := make([]personalagentsrepo.StandingGoal, 0, len(cfg.Goals))
	for _, g := range cfg.Goals {
		if g.Enabled && strings.TrimSpace(g.Text) != "" {
			out = append(out, g)
		}
	}
	return out
}

// NewProtocolProactivePlanner builds a stateless ProactivePlannerFunc backed by
// an injected worker_protocol=1 NDJSON transport (such as the installed
// otto-plugin-personal-agents worker's op="plan" proactive batch).
func NewProtocolProactivePlanner(exchange func(context.Context, []byte) ([]byte, error)) ProactivePlannerFunc {
	return func(ctx context.Context, inputs []ProactivePlanInput, now chronotime.Time) ([]*string, error) {
		if exchange == nil {
			return nil, errors.New("proactive worker exchange not configured")
		}
		if len(inputs) == 0 || len(inputs) > maxProactiveBatchRows {
			return nil, errors.New("proactive batch size out of bounds")
		}
		rows := make([]proactiveWorkerRow, 0, len(inputs))
		eligiblePerRow := make([][]personalagentsrepo.StandingGoal, 0, len(inputs))
		rowIndices := make([]int, 0, len(inputs))
		for i, in := range inputs {
			if !in.Autonomy.Proactive.Enabled {
				continue
			}
			eligible := eligibleProactiveGoals(in.Autonomy)
			if len(eligible) > maxProactiveStandingGoals {
				return nil, errors.New("proactive standing goals exceed worker bound")
			}
			lasts := make([]*chronotime.Time, 0, len(eligible))
			for _, g := range eligible {
				lasts = append(lasts, parseStamp(g.LastRunAt))
			}
			rows = append(rows, proactiveWorkerRow{
				RunsPerDay:   in.Autonomy.Proactive.RunsPerDay,
				Used:         in.Used,
				EligibleLast: lasts,
			})
			eligiblePerRow = append(eligiblePerRow, eligible)
			rowIndices = append(rowIndices, i)
		}
		out := make([]*string, len(inputs))
		if len(rows) == 0 {
			return out, nil
		}
		frame, err := json.Marshal(proactiveWorkerRequest{
			Version: proactiveWorkerProtocolVersion,
			Input: proactiveWorkerPayload{
				Op:        "plan",
				Now:       now,
				Proactive: rows,
			},
		})
		if err != nil {
			return nil, err
		}
		rawReply, err := exchange(ctx, append(frame, '\n'))
		if err != nil {
			return nil, err
		}
		var reply proactiveWorkerResponse
		if err := json.Unmarshal(rawReply, &reply); err != nil {
			return nil, err
		}
		if reply.Version != proactiveWorkerProtocolVersion || reply.Error != "" || reply.Output == nil || len(reply.Output.Value) != len(rows) {
			return nil, errors.New("proactive worker declined batch plan")
		}
		for j, choice := range reply.Output.Value {
			if choice == nil {
				continue
			}
			idx := *choice
			if idx < 0 || idx >= len(eligiblePerRow[j]) {
				return nil, errors.New("proactive worker returned out-of-range goal index")
			}
			id := eligiblePerRow[j][idx].ID
			out[rowIndices[j]] = &id
		}
		return out, nil
	}
}

// NewValidatedPackageProactivePlanner verifies otto-plugin.json (schema=1,
// plugin="personal-agents", host_abi=1, worker_protocol=1), canonical
// non-symlink containment, and executable SHA-256 before running one bounded
// stdin/stdout worker_protocol=1 proactive batch plan with an empty child env.
func NewValidatedPackageProactivePlanner(versionDir string, timeout time.Duration) ProactivePlannerFunc {
	return NewProtocolProactivePlanner(func(ctx context.Context, frame []byte) ([]byte, error) {
		return runValidatedPersonalAgentsWorkerFrame(ctx, versionDir, timeout, frame)
	})
}

// NewToggledProactivePlanner gates optional Personal Agents proactive-goal
// worker execution strictly behind an explicit opt-in toggle. When disabled or
// when versionDir is empty or missing, returns nil so Engine.proactiveTick
// executes native NextProactiveGoal directly.
func NewToggledProactivePlanner(enabled bool, versionDir string, timeout time.Duration) ProactivePlannerFunc {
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
	return NewValidatedPackageProactivePlanner(dir, timeout)
}
