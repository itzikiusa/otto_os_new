package personalagentshttp

import (
	_ "embed"
	"encoding/json"
	"otto/internal/personalagentsrepo"
)

// These exact authored source presets are content data, never executed.
//
//go:embed _assets/presets.json
var sourcePresets []byte

type preset struct {
	Agent     personalagentsrepo.NewPersonalAgent
	Schedules []personalagentsrepo.NewAgentSchedule
}

func presetAgents(workspace string) []preset {
	var source []struct {
		Name      string `json:"name"`
		Avatar    string `json:"avatar"`
		Soul      string `json:"soul_md"`
		Schedules []struct {
			Schedule  json.RawMessage `json:"schedule"`
			Directive string          `json:"directive"`
		} `json:"schedules"`
	}
	if e := json.Unmarshal(sourcePresets, &source); e != nil {
		panic("invalid compiled personal agent presets: " + e.Error())
	}
	out := make([]preset, 0, len(source))
	for _, v := range source {
		a := personalagentsrepo.NewPersonalAgentDefaults(workspace, v.Name)
		a.Avatar = v.Avatar
		a.SoulMD = v.Soul
		a.Enabled = false
		a.CreatedBy = nil
		schedules := []personalagentsrepo.NewAgentSchedule{}
		for _, s := range v.Schedules {
			schedules = append(schedules, personalagentsrepo.NewAgentSchedule{Schedule: s.Schedule, Timezone: "UTC", Directive: s.Directive, Enabled: true})
		}
		out = append(out, preset{a, schedules})
	}
	return out
}
