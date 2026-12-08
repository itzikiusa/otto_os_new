package orchestrator

import (
	"context"
	"fmt"
)

// These narrow interfaces represent real scoped host effects. The HTTP host
// must revalidate the submitted plan against fresh authorized context first.
type PlanSpawner interface {
	SpawnAgent(context.Context, string) (string, error)
	OpenConnection(context.Context, string) (string, error)
}
type PlanIO interface {
	Broadcast(context.Context, string) ([]string, error)
	RunCommand(context.Context, string, string) error
}
type ActionResult struct {
	ActionIndex int      `json:"action_index"`
	OK          bool     `json:"ok"`
	Detail      string   `json:"detail"`
	SessionIDs  []string `json:"session_ids"`
}
type ExecuteResponse struct {
	Results []ActionResult `json:"results"`
}

func Execute(ctx context.Context, plan ActionPlan, spawner PlanSpawner, input PlanIO) ExecuteResponse {
	out := ExecuteResponse{Results: make([]ActionResult, 0, min(len(plan), 64))}
	for i, a := range plan {
		result := ActionResult{ActionIndex: i, SessionIDs: []string{}}
		switch a.Kind {
		case SpawnSessions:
			var failure error
			for n := uint8(0); n < a.Count; n++ {
				id, e := spawner.SpawnAgent(ctx, a.Provider)
				if e != nil {
					failure = e
					break
				}
				result.SessionIDs = append(result.SessionIDs, id)
			}
			if failure == nil {
				result.OK = true
				result.Detail = fmt.Sprintf("spawned %d %s session(s)", len(result.SessionIDs), a.Provider)
			} else {
				result.Detail = fmt.Sprintf("spawned %d of %d %s session(s): %s", len(result.SessionIDs), a.Count, a.Provider, failure)
			}
		case Broadcast:
			ids, e := input.Broadcast(ctx, a.Text)
			if e != nil {
				result.Detail = "broadcast failed: " + e.Error()
			} else {
				result.OK = true
				result.SessionIDs = append(result.SessionIDs, ids...)
				result.Detail = fmt.Sprintf("broadcast to %d session(s)", len(ids))
			}
		case OpenConnection:
			id, e := spawner.OpenConnection(ctx, a.ConnectionID)
			if e != nil {
				result.Detail = "open connection failed: " + e.Error()
			} else {
				result.OK = true
				result.SessionIDs = append(result.SessionIDs, id)
				result.Detail = "opened connection " + a.ConnectionID
			}
		case RunCommand:
			if e := input.RunCommand(ctx, a.SessionID, a.Text); e != nil {
				result.Detail = "run command failed: " + e.Error()
			} else {
				result.OK = true
				result.SessionIDs = append(result.SessionIDs, a.SessionID)
				result.Detail = "command sent"
			}
		default:
			result.Detail = fmt.Sprintf("unknown action %q", a.Kind)
		}
		out.Results = append(out.Results, result)
	}
	return out
}
