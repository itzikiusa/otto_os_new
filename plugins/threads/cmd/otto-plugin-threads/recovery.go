package main

// Recovery sees only state, ordinals and presence flags. Persistence, approval
// responses, queue dispatch and provider process ownership stay in Otto.
type recoveryRequest struct {
	Sessions [][]recoveryEntry `json:"sessions"`
}

type recoveryEntry struct {
	Kind       string `json:"kind"`
	Status     string `json:"status"`
	Ordinal    uint32 `json:"ordinal"`
	Streaming  bool   `json:"streaming"`
	Background bool   `json:"background"`
}

type recoveryPlan struct {
	Settle        []bool `json:"settle"`
	LatestTurn    *int   `json:"latest_turn"`
	CutTurn       *int   `json:"cut_turn"`
	BackgroundCut bool   `json:"background_cut"`
}

func (input recoveryRequest) plan() []recoveryPlan {
	plans := make([]recoveryPlan, len(input.Sessions))
	for index, rows := range input.Sessions {
		plans[index] = planRecovery(rows)
	}
	return plans
}

func planRecovery(rows []recoveryEntry) recoveryPlan {
	result := recoveryPlan{Settle: make([]bool, len(rows))}
	for index, entry := range rows {
		switch entry.Kind {
		case "turn":
			if result.LatestTurn == nil || entry.Ordinal > rows[*result.LatestTurn].Ordinal {
				result.LatestTurn = &index
			}
			if entry.Status == "pending" || entry.Status == "running" {
				result.Settle[index] = true
				if result.CutTurn == nil || entry.Ordinal > rows[*result.CutTurn].Ordinal {
					result.CutTurn = &index
				}
			}
		case "item":
			switch entry.Status {
			case "idle", "pending", "running", "waiting":
				result.Settle[index] = true
			default:
				result.Settle[index] = entry.Streaming
			}
		case "request":
			result.Settle[index] = entry.Status == "pending"
		case "provider":
			result.Settle[index] = entry.Status != "stopped" || entry.Background
			result.BackgroundCut = result.BackgroundCut || entry.Background
		}
	}
	return result
}
