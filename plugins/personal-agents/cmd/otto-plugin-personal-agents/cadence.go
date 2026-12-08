package main

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/itzikiusa/otto-plugin-personal-agents/internal/cadence"
)

const (
	maxPreviewFires  = 5
	maxTaskTickRows  = 32
	maxStandingGoals = 20
)

type taskTickRow struct {
	Spec    json.RawMessage  `json:"spec"`
	Zone    string           `json:"zone"`
	Last    *cadence.Instant `json:"last"`
	Armed   *cadence.Instant `json:"armed"`
	Created *cadence.Instant `json:"created"`
}

type proactiveRow struct {
	RunsPerDay   uint32             `json:"runs_per_day"`
	Used         int64              `json:"used"`
	EligibleLast []*cadence.Instant `json:"eligible_last"`
}

type cadenceRequest struct {
	Op         string                 `json:"op"`
	Spec       json.RawMessage        `json:"spec"`
	Zone       string                 `json:"zone"`
	TZDB       string                 `json:"tzdb"`
	Now        *cadence.Instant       `json:"now"`
	Last       *cadence.Instant       `json:"last"`
	Created    *cadence.Instant       `json:"created"`
	Armed      *cadence.Instant       `json:"armed"`
	Expression string                 `json:"expression"`
	WasEnabled bool                   `json:"was_enabled"`
	Enabled    *bool                  `json:"enabled"`
	NewSpec    *json.RawMessage       `json:"new_spec"`
	OldTZ      string                 `json:"old_tz"`
	NewTZ      *string                `json:"new_tz"`
	Limit      int                    `json:"limit"`
	Tasks      []taskTickRow          `json:"tasks"`
	Proactive  []proactiveRow         `json:"proactive"`
	Delivery   *cadence.DeliveryInput `json:"delivery"`
	Retry      *cadence.RetryInput    `json:"retry"`
}

type valueResult struct {
	Value any `json:"value"`
}

type invalidResult struct {
	Error string `json:"error"`
}

func evaluate(input []byte) (any, error) {
	var req cadenceRequest
	if err := json.Unmarshal(input, &req); err != nil {
		return nil, errors.New("invalid cadence input")
	}
	if req.TZDB != "" && req.TZDB != cadence.TZDBVersion {
		return nil, errors.New("unsupported cadence timezone database")
	}
	if req.Op == "delivery" {
		if req.Delivery == nil || req.Retry != nil || req.Tasks != nil || req.Proactive != nil {
			return nil, errors.New("invalid delivery plan")
		}
		plan, err := cadence.PlanDelivery(*req.Delivery)
		if err != nil {
			return nil, err
		}
		return valueResult{plan}, nil
	}
	if req.Op == "retry" {
		if req.Retry == nil || req.Delivery != nil || req.Tasks != nil || req.Proactive != nil {
			return nil, errors.New("invalid retry plan")
		}
		plan, err := cadence.PlanRetry(*req.Retry)
		if err != nil {
			return nil, err
		}
		return valueResult{plan}, nil
	}
	if req.Op == "plan" && req.Proactive != nil {
		if req.Now == nil || req.Tasks != nil || len(req.Proactive) == 0 || len(req.Proactive) > maxTaskTickRows {
			return nil, errors.New("invalid proactive scan")
		}
		chosen := make([]*int, 0, len(req.Proactive))
		for _, row := range req.Proactive {
			if row.EligibleLast == nil || len(row.EligibleLast) > maxStandingGoals {
				return nil, errors.New("invalid proactive schedule")
			}
			chosen = append(chosen, cadence.NextProactiveGoal(*req.Now, row.RunsPerDay, row.Used, row.EligibleLast))
		}
		return valueResult{chosen}, nil
	}
	if req.Op == "plan" && req.Tasks != nil {
		if req.Now == nil || len(req.Tasks) == 0 || len(req.Tasks) > maxTaskTickRows {
			return nil, errors.New("invalid scheduled task tick")
		}
		plans := make([]cadence.TaskTick, 0, len(req.Tasks))
		zones := make(map[string]*time.Location)
		for _, task := range req.Tasks {
			zone, ok := zones[task.Zone]
			if !ok {
				zone = cadence.TaskTZ(task.Zone)
				zones[task.Zone] = zone
			}
			plans = append(plans, cadence.PlanTaskTick(task.Spec, task.Last, task.Armed, task.Created, *req.Now, zone))
		}
		return valueResult{plans}, nil
	}
	zone := cadence.TaskTZ(req.Zone)
	switch req.Op {
	case "describe":
		return valueResult{cadence.Describe(req.Spec, zone)}, nil
	case "once":
		return valueResult{cadence.OnceAt(req.Spec, zone)}, nil
	case "effective":
		return valueResult{cadence.EffectiveCursor(req.Spec, req.Last, req.Armed)}, nil
	case "rearms":
		return valueResult{cadence.Rearms(req.WasEnabled, req.Enabled, req.Spec, req.NewSpec, req.OldTZ, req.NewTZ)}, nil
	case "rearms_once":
		return valueResult{cadence.RearmsOnce(req.Spec, req.NewSpec)}, nil
	case "cron", "cron_next":
		schedule, err := cadence.ParseCron(req.Expression)
		if err != nil {
			return invalidResult{err.Error()}, nil
		}
		if req.Op == "cron" {
			return valueResult{true}, nil
		}
		if req.Now == nil {
			return nil, errors.New("missing cadence time")
		}
		return valueResult{schedule.NextAfter(*req.Now, zone)}, nil
	case "validate", "next", "due", "since", "served", "preview", "plan":
		return evaluateAt(req, zone)
	default:
		return nil, errors.New("invalid cadence operation")
	}
}

func evaluateAt(req cadenceRequest, zone *time.Location) (any, error) {
	if req.Now == nil {
		return nil, errors.New("missing cadence time")
	}
	now := *req.Now
	switch req.Op {
	case "validate":
		if err := cadence.ValidateAt(req.Spec, now); err != nil {
			return invalidResult{err.Error()}, nil
		}
		return valueResult{true}, nil
	case "next":
		return valueResult{cadence.NextRun(req.Spec, now, zone)}, nil
	case "due":
		return valueResult{cadence.IsDue(req.Spec, req.Last, now, zone)}, nil
	case "since":
		return valueResult{cadence.IsDueSince(req.Spec, req.Last, req.Created, now, zone)}, nil
	case "served":
		return valueResult{cadence.ServedOccurrence(req.Spec, req.Last, req.Created, now, zone)}, nil
	case "preview":
		if req.Limit < 1 || req.Limit > maxPreviewFires {
			return nil, errors.New("invalid cadence preview limit")
		}
		fires := make([]cadence.Instant, 0, req.Limit)
		for len(fires) < req.Limit {
			next := cadence.NextRun(req.Spec, now, zone)
			if next == nil {
				break
			}
			fires = append(fires, *next)
			now = *next
		}
		return valueResult{fires}, nil
	case "plan":
		cursor := cadence.EffectiveCursor(req.Spec, req.Last, req.Armed)
		return valueResult{cadence.IsDueSince(req.Spec, cursor, req.Created, now, zone)}, nil
	default:
		return nil, errors.New("invalid cadence operation")
	}
}
