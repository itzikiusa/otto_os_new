package daemon

import (
	"context"
	"encoding/json"
	"strconv"

	"otto/internal/core"
	"otto/internal/serdejson"
	"otto/internal/spa"
	"otto/internal/telemetry"
)

const jenkinsBuildLiveOperation = "build_live"
const jenkinsBuildLiveTree = "number,result,building,timestamp,duration,estimatedDuration,displayName"

func (h *jenkinsReadHost) readBuildLive(ctx context.Context, remote jenkinsReadTarget, auth jenkinsReadCredentials,
	worker spa.VerifiedFirstPartyWorker, q jenkinsBuildRead,
) (jenkinsHeaderView, error) {
	stages := make(chan jenkinsStagesRead, 1)
	go func() {
		stages <- h.readQualifiedBuildStages(ctx, remote, auth, worker, q)
	}()
	path := q.jobPath + strconv.FormatUint(q.number, 10) + "/api/json"
	detail, err := telemetry.MeasureResult(ctx, "jenkins.build_live", func(ctx context.Context) (jenkinsHeaderDetail, error) {
		var detail jenkinsHeaderDetail
		body, err := remote.get(ctx, remote.jobURL(path, jenkinsBuildLiveTree), auth, "build status")
		if err != nil {
			return detail, err
		}
		input, err := jenkinsLiveWorkerDocument(body, auth)
		if err != nil {
			return detail, err
		}
		failed := core.Error{Kind: core.Upstream, Detail: "The installed CI worker could not project the Jenkins build status."}
		output, err := h.projectBuildRead(ctx, worker, jenkinsBuildLiveOperation, input, '{', failed)
		if err != nil {
			return detail, err
		}
		if json.Unmarshal(output, &detail) != nil {
			return detail, failed
		}
		return detail, nil
	})
	stage := <-stages
	return jenkinsHeaderView{Detail: detail, Stages: stage.Stages, StagesError: stage.StagesError}, err
}

// Forward only the requested primitive Jenkins fields. Scrub any reflected
// Basic credential from text before the response reaches plug-in IPC.
func jenkinsLiveWorkerDocument(body []byte, auth jenkinsReadCredentials) ([]byte, error) {
	valid, err := serdejson.ParseValue(body)
	if err != nil {
		return nil, core.Error{Kind: core.Upstream, Detail: "Jenkins answered the build status with unexpected JSON."}
	}
	row := jenkinsJSONObject(valid)
	input := make(map[string]any, 7)
	for _, name := range []string{"number", "timestamp", "duration", "estimatedDuration"} {
		if raw := row[name]; len(raw) > 0 && (raw[0] == '-' || raw[0] >= '0' && raw[0] <= '9') {
			input[name] = raw
		}
	}
	input["building"] = jenkinsScalar[bool](row["building"])
	if result := jenkinsScalar[*string](row["result"]); result != nil {
		input["result"] = maskJenkinsLogCredentials(*result, auth)
	}
	input["displayName"] = maskJenkinsLogCredentials(jenkinsJSONString(row["displayName"]), auth)
	return json.Marshal(input)
}
