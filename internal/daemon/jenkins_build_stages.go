package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"otto/internal/core"
	"otto/internal/spa"
)

const jenkinsStageSourceTTL = 10 * time.Minute
const jenkinsStageSourceMaxControllers = 256

type jenkinsStageSource struct {
	operation string
	at        time.Time
}

type jenkinsStageProjection struct {
	Source string            `json:"source"`
	Stages []json.RawMessage `json:"stages"`
}

type jenkinsStagesRead struct {
	Stages      json.RawMessage `json:"stages"`
	StagesError *string         `json:"stages_error"`
}

func (b *jenkinsBuildState) currentStageSource(controller string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	entry := b.stages[controller]
	if time.Since(entry.at) >= jenkinsStageSourceTTL {
		return ""
	}
	return entry.operation
}

func (b *jenkinsBuildState) rememberStageSource(controller, operation string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.stages == nil {
		b.stages = make(map[string]jenkinsStageSource)
	} else if _, exists := b.stages[controller]; !exists && len(b.stages) >= jenkinsStageSourceMaxControllers {
		clear(b.stages)
	}
	b.stages[controller] = jenkinsStageSource{operation, time.Now()}
}

func (b *jenkinsBuildState) forgetStageSource(controller, operation string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.stages[controller].operation == operation {
		delete(b.stages, controller)
	}
}

func (h *jenkinsReadHost) readQualifiedBuildStages(ctx context.Context, remote jenkinsReadTarget, auth jenkinsReadCredentials,
	worker spa.VerifiedFirstPartyWorker, q jenkinsBuildRead,
) jenkinsStagesRead {
	for _, operation := range []string{"stage_graph", "stage_view"} {
		if err := h.qualifyBuildProjection(ctx, worker, operation); err != nil {
			message := jenkinsReadErrorDetail(err)
			return jenkinsStagesRead{Stages: json.RawMessage(`{"source":"none","stages":[]}`), StagesError: &message}
		}
	}
	return h.readBuildStages(ctx, remote, auth, worker, q)
}

func (h *jenkinsReadHost) readBuildStages(ctx context.Context, remote jenkinsReadTarget, auth jenkinsReadCredentials,
	worker spa.VerifiedFirstPartyWorker, q jenkinsBuildRead,
) jenkinsStagesRead {
	const (
		graph = "stage_graph"
		view  = "stage_view"
	)
	controller := remote.base.String()
	path := q.jobPath + strconv.FormatUint(q.number, 10) + "/"
	probe := func(operation string) (json.RawMessage, error) {
		endpoint, source := "stages/tree", "graph_view"
		if operation == view {
			endpoint, source = "wfapi/describe", "stage_view"
		}
		body, err := remote.get(ctx, remote.jobURL(path+endpoint, ""), auth, "build stages")
		if err != nil {
			return nil, err
		}
		failed := core.Error{Kind: core.Upstream, Detail: "The installed CI worker could not decode the Jenkins stage timeline."}
		result, err := h.projectBuildRead(ctx, worker, operation, body, '{', failed)
		if err != nil {
			return nil, err
		}
		var shape jenkinsStageProjection
		if json.Unmarshal(result, &shape) != nil || shape.Source != source || shape.Stages == nil {
			return nil, failed
		}
		h.builds.rememberStageSource(controller, operation)
		return result, nil
	}
	operations := []string{graph, view}
	if h.builds.currentStageSource(controller) == view {
		operations = []string{view, graph, view}
	}
	empty := json.RawMessage(`{"source":"none","stages":[]}`)
	for _, operation := range operations {
		page, err := probe(operation)
		if err == nil {
			return jenkinsStagesRead{Stages: page}
		}
		var problem core.Error
		if !errors.As(err, &problem) || problem.Kind != core.NotFound {
			message := jenkinsReadErrorDetail(err)
			return jenkinsStagesRead{Stages: empty, StagesError: &message}
		}
		h.builds.forgetStageSource(controller, operation)
	}
	return jenkinsStagesRead{Stages: empty}
}
