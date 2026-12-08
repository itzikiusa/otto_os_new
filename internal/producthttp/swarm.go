package producthttp

import (
	"encoding/json"
	"net/http"
	"otto/internal/auth"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"otto/internal/swarmrepo"
)

// The run projection preserves all source fields and source f64 serialization,
// including null for a nonfinite captured cost rather than a response failure.
type linkRun swarmrepo.SwarmRun

func (v linkRun) MarshalJSON() ([]byte, error) {
	type alias linkRun
	var cost json.RawMessage = json.RawMessage("null")
	if v.CostUSD != nil {
		cost = serdejson.MarshalFloat64(*v.CostUSD)
	}
	return json.Marshal(struct {
		alias
		Cost json.RawMessage `json:"cost_usd"`
	}{alias(v), cost})
}

type storySwarmLink struct {
	Project   *swarmrepo.SwarmProject `json:"project"`
	Tasks     []swarmrepo.SwarmTask   `json:"tasks"`
	Runs      []linkRun               `json:"runs"`
	Artifacts []string                `json:"artifacts"`
	PRs       []string                `json:"prs"`
	Reviews   []string                `json:"reviews"`
	CostUSD   json.RawMessage         `json:"cost_usd"`
}

func (h *Handler) swarmLink(w http.ResponseWriter, r *http.Request, a auth.Context, sid string) {
	story, err := h.o.Repository.GetStory(r.Context(), sid)
	if err == nil {
		err = h.roles.Check(r.Context(), a.EffectiveUser, story.WorkspaceID, auth.Viewer)
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	out := storySwarmLink{Tasks: []swarmrepo.SwarmTask{}, Runs: []linkRun{}, Artifacts: []string{}, PRs: []string{}, Reviews: []string{}, CostUSD: serdejson.MarshalFloat64(0)}
	// The source explicitly permits hosts with no Swarm layer.
	if h.o.Swarm == nil {
		write(w, r, 200, out)
		return
	}
	out.Project, err = h.o.Swarm.ProjectForStory(r.Context(), sid)
	if err != nil {
		problem(w, r, err)
		return
	}
	if out.Project == nil {
		write(w, r, 200, out)
		return
	}
	if tasks, e := h.o.Swarm.ListTasks(r.Context(), out.Project.ID); e == nil {
		out.Tasks = tasks
	}
	runs, e := h.o.Swarm.ListRuns(r.Context(), swarmrepo.RunFilter{ProjectID: &out.Project.ID})
	cost := 0.0
	if e == nil {
		for _, run := range runs {
			out.Runs = append(out.Runs, linkRun(run))
			if run.CostUSD != nil {
				cost += *run.CostUSD
			}
			if run.Result == nil {
				continue
			}
			// Repository Result is an already-materialized source Value; do not parse
			// numbers a second time while extracting only the requested string arrays.
			v, e := orderedjson.DecodeMaterialized(*run.Result)
			if e != nil {
				continue
			}
			obj, ok := v.(*orderedjson.Object)
			if !ok {
				continue
			}
			for _, field := range []struct {
				key string
				dst *[]string
			}{{"artifacts", &out.Artifacts}, {"prs", &out.PRs}, {"reviews", &out.Reviews}} {
				value, _ := obj.Get(field.key)
				if arr, ok := value.([]any); ok {
					for _, item := range arr {
						if s, ok := item.(string); ok {
							*field.dst = append(*field.dst, s)
						}
					}
				}
			}
		}
	}
	out.CostUSD = serdejson.MarshalFloat64(cost)
	write(w, r, 200, out)
}
