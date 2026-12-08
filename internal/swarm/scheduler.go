package swarm

import (
	"encoding/json"
	"strings"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"otto/internal/cadence"
	"otto/internal/chronotime"
	"otto/internal/swarmrepo"
)

func ScheduledTurnOpen(status string, pauseReason *string, underVerification bool) bool {
	return status == "active" && (pauseReason == nil || *pauseReason == "") && !underVerification
}

// Nil is a failed source read, never a zero/idle fallback.
func ScheduleSlotOpen(activeRuns *int64, agentBusy *bool, cap int64) bool {
	return activeRuns != nil && agentBusy != nil && !*agentBusy && *activeRuns < cap
}
func AgentFitScore(agent swarmrepo.SwarmAgent, lowerHay string) int32 {
	var score int32
	for _, word := range strings.Fields(cases.Lower(language.Und).String(agent.Title + " " + agent.Specialization)) {
		if len(word) >= 4 && strings.Contains(lowerHay, word) {
			score++
		}
	}
	return score
}
func IdleAgents(agents []swarmrepo.SwarmAgent, busy, verifying map[string]struct{}) []swarmrepo.SwarmAgent {
	out := []swarmrepo.SwarmAgent{}
	for _, a := range agents {
		_, b := busy[a.ID]
		_, v := verifying[a.ID]
		if a.Status == "active" && !b && !v {
			out = append(out, a)
		}
	}
	return out
}

type RebalanceMove struct {
	TaskIndex int
	Agent     swarmrepo.SwarmAgent
}

func PlanRebalance(ready []swarmrepo.SwarmTask, idle []swarmrepo.SwarmAgent, cap, active int64) []RebalanceMove {
	available := append([]swarmrepo.SwarmAgent{}, idle...)
	slots := cap - active
	out := []RebalanceMove{}
	for i, t := range ready {
		if slots <= 0 || len(available) == 0 {
			break
		}
		alreadyIdle := false
		if t.AssigneeAgentID != nil {
			for _, a := range available {
				if a.ID == *t.AssigneeAgentID {
					alreadyIdle = true
					break
				}
			}
		}
		if alreadyIdle {
			slots--
			continue
		}
		hay := cases.Lower(language.Und).String(t.Title + " " + t.Description)
		best := 0
		score := AgentFitScore(available[0], hay)
		// Rust Iterator.max_by_key chooses the LAST equal score.
		for j := 1; j < len(available); j++ {
			if next := AgentFitScore(available[j], hay); next >= score {
				best = j
				score = next
			}
		}
		out = append(out, RebalanceMove{i, available[best]})
		available = append(available[:best], available[best+1:]...)
		slots--
	}
	return out
}

// ScheduleDue delegates to the same calendar as Scheduled Tasks and workflow
// triggers. Only Swarm's historical absent-weekday Tuesday default is added.
func ScheduleDue(raw json.RawMessage, created *chronotime.Time, now chronotime.Time) bool {
	var spec map[string]json.RawMessage
	if json.Unmarshal(raw, &spec) != nil || spec == nil {
		return false
	}
	var kind string
	_ = json.Unmarshal(spec["cadence"], &kind)
	if _, ok := spec["weekday"]; kind == "weekly" && !ok {
		spec["weekday"] = json.RawMessage(`1`)
	}
	normalized, e := json.Marshal(spec)
	if e != nil {
		return false
	}
	parse := func(key string) *chronotime.Time {
		var text string
		if json.Unmarshal(spec[key], &text) != nil {
			return nil
		}
		v, e := chronotime.ParseRFC3339(text)
		if e != nil {
			return nil
		}
		return &v
	}
	last := cadence.EffectiveCursor(normalized, parse("last_run"), parse("armed_at"))
	var zone string
	_ = json.Unmarshal(spec["timezone"], &zone)
	return cadence.IsDueSince(normalized, last, created, now, cadence.TaskTZ(zone))
}
