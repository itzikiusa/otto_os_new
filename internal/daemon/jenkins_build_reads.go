package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"otto/internal/core"
	"otto/internal/spa"
	"otto/internal/telemetry"
)

const jenkinsBuildsTree = "builds[number,result,building,timestamp,duration]{0,30}"
const jenkinsParametersTree = "property[parameterDefinitions[name,type,description,defaultParameterValue[value],choices]]"

type jenkinsBuildState struct {
	// Each fixed projection key remembers only one verified worker. The mutex
	// never spans any I/O or process launch.
	mu        sync.Mutex
	qualified map[string]spa.VerifiedFirstPartyWorker
	stages    map[string]jenkinsStageSource
}

type jenkinsProjectionInput struct {
	Operation string `json:"operation"`
	Body      string `json:"body"`
}

func (h *jenkinsReadHost) qualifyBuildProjection(ctx context.Context, worker spa.VerifiedFirstPartyWorker, operation string) error {
	h.builds.mu.Lock()
	qualified := h.builds.qualified[operation] == worker
	h.builds.mu.Unlock()
	if qualified {
		return nil
	}
	// Verify each selected worker with public synthetic data before using
	// controller credentials or making any origin request.
	if operation == jenkinsLogProjectionOperation {
		return h.qualifyJenkinsLogProjection(ctx, worker)
	}
	body, opening, source := `{"stages":[]}`, byte('{'), "stage_view"
	switch operation {
	case "list_builds":
		body, opening = `{"builds":[]}`, '['
	case "stage_graph":
		body, source = `{"data":{"stages":[]}}`, "graph_view"
	case jenkinsBuildLiveOperation:
		body = `{"number":42,"result":null,"building":true,"timestamp":7,"duration":12,"estimatedDuration":54,"displayName":"#42"}`
	}
	failed := core.Error{Kind: core.Upstream, Detail: "The installed CI worker lacks the requested Jenkins build operation."}
	output, err := h.projectJenkinsWire(ctx, worker, jenkinsProjectionInput{operation, body}, opening, failed)
	if err != nil {
		return err
	}
	if operation == jenkinsBuildLiveOperation {
		const expected = `{"number":42,"result":null,"building":true,"timestamp":7,"duration_ms":12,"display_name":"#42","estimated_duration_ms":54,"causes":[],"parameters":[],"changes":[],"artifacts":[],"extras_loaded":false}`
		if !bytes.Equal(output, []byte(expected)) {
			return failed
		}
	} else if opening == '[' {
		if !bytes.Equal(output, []byte("[]")) {
			return failed
		}
	} else {
		var page jenkinsStageProjection
		if json.Unmarshal(output, &page) != nil || page.Source != source || page.Stages == nil || len(page.Stages) != 0 {
			return failed
		}
	}
	h.builds.mu.Lock()
	defer h.builds.mu.Unlock()
	if h.builds.qualified == nil {
		h.builds.qualified = make(map[string]spa.VerifiedFirstPartyWorker)
	}
	h.builds.qualified[operation] = worker
	return nil
}

type jenkinsBuildRead struct {
	probeOnly     bool
	includeCauses bool
	mode          string
	tests         string
	jobPath       string
	number        uint64
}

func parseJenkinsBuildRead(raw string, build bool) (jenkinsBuildRead, error) {
	var q jenkinsBuildRead
	bad := core.Error{Kind: core.Invalid, Detail: "invalid Jenkins build request"}
	values, err := url.ParseQuery(raw)
	if err != nil || len(values["job"]) != 1 || strings.Trim(values.Get("job"), "/") == "" {
		return q, bad
	}
	q.jobPath, err = jenkinsEscapedJobPath(values.Get("job"))
	if err != nil {
		return q, err
	}
	if build {
		if len(values["number"]) != 1 || len(values["mode"]) > 1 || len(values["tests"]) > 1 {
			return q, bad
		}
		q.number, err = strconv.ParseUint(values.Get("number"), 10, 64)
		if err != nil {
			return q, bad
		}
		q.mode, q.tests = values.Get("mode"), values.Get("tests")
		return q, nil
	}
	for key, field := range map[string]*bool{"probe_only": &q.probeOnly, "include_causes": &q.includeCauses} {
		if args, exists := values[key]; exists {
			if len(args) != 1 || (args[0] != "true" && args[0] != "false") {
				return q, bad
			}
			*field = args[0] == "true"
		}
	}
	return q, nil
}

func (h *jenkinsReadHost) job(c *gin.Context) {
	q, err := parseJenkinsBuildRead(c.Request.URL.RawQuery, false)
	if err != nil {
		WriteProblem(c.Writer, err)
		return
	}
	if q.includeCauses && !q.probeOnly {
		jenkinsUnavailableBuildMode(c)
		return
	}
	required := []string{"list_builds"}
	if q.probeOnly {
		required = nil
	}
	h.serveJenkinsBuildRead(c, required, func(ctx context.Context, remote jenkinsReadTarget, auth jenkinsReadCredentials, worker spa.VerifiedFirstPartyWorker) (any, error) {
		return h.readJobView(ctx, remote, auth, worker, q)
	})
}

func (h *jenkinsReadHost) build(c *gin.Context) {
	q, err := parseJenkinsBuildRead(c.Request.URL.RawQuery, true)
	if err != nil {
		WriteProblem(c.Writer, err)
		return
	}
	switch q.mode {
	case "live":
		h.serveJenkinsBuildRead(c, []string{jenkinsBuildLiveOperation},
			func(ctx context.Context, remote jenkinsReadTarget, auth jenkinsReadCredentials, worker spa.VerifiedFirstPartyWorker) (any, error) {
				return h.readBuildLive(ctx, remote, auth, worker, q)
			})
	case "stages":
		h.serveJenkinsBuildRead(c, []string{"stage_graph", "stage_view"},
			func(ctx context.Context, remote jenkinsReadTarget, auth jenkinsReadCredentials, worker spa.VerifiedFirstPartyWorker) (any, error) {
				return h.readBuildStages(ctx, remote, auth, worker, q), nil
			})
	case "header":
		if q.tests == "full" {
			jenkinsUnavailableBuildMode(c)
			return
		}
		h.serveJenkinsBuildRead(c, nil,
			func(ctx context.Context, remote jenkinsReadTarget, auth jenkinsReadCredentials, worker spa.VerifiedFirstPartyWorker) (any, error) {
				return h.readBuildHeader(ctx, remote, auth, worker, q)
			})
	default:
		jenkinsUnavailableBuildMode(c)
	}
}

func jenkinsUnavailableBuildMode(c *gin.Context) {
	writeJSON(c.Writer, c.Request, http.StatusNotImplemented, core.Problem{
		Code: "not_implemented", Message: "The installed CI runtime does not support this Jenkins build view.",
	})
}

func (h *jenkinsReadHost) serveJenkinsBuildRead(c *gin.Context, required []string, read func(context.Context, jenkinsReadTarget, jenkinsReadCredentials, spa.VerifiedFirstPartyWorker) (any, error)) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
	defer cancel()
	stop := context.AfterFunc(h.ctx, cancel)
	defer stop()
	if h.ctx.Err() != nil || ctx.Err() != nil {
		return
	}
	select {
	case h.jobReads <- struct{}{}:
		defer func() { <-h.jobReads }()
	default:
		WriteProblem(c.Writer, core.Error{Kind: core.Upstream, Detail: "Jenkins build reads are busy. Retry shortly."})
		return
	}
	item, err := h.controller(ctx, c.Param("id"))
	if err != nil {
		WriteProblem(c.Writer, err)
		return
	}
	worker, err := h.selectedCIWorker()
	if err != nil {
		WriteProblem(c.Writer, err)
		return
	}
	remote, err := h.jenkinsReadTarget(item)
	if err != nil {
		WriteProblem(c.Writer, err)
		return
	}
	for _, op := range required {
		if err := h.qualifyBuildProjection(ctx, worker, op); err != nil {
			WriteProblem(c.Writer, err)
			return
		}
	}
	auth, err := h.jenkinsCredentials(item)
	if err != nil {
		WriteProblem(c.Writer, err)
		return
	}
	result, err := read(ctx, remote, auth, worker)
	if err != nil {
		WriteProblem(c.Writer, err)
		return
	}
	writeJSON(c.Writer, c.Request, http.StatusOK, result)
}

func (remote jenkinsReadTarget) jobURL(escapedPath, tree string) *url.URL {
	target := remote.treeURL(escapedPath, tree)
	target.Path, _ = url.PathUnescape(target.RawPath)
	if tree == "" {
		target.RawQuery = ""
	}
	return target
}

type jenkinsJobView struct {
	Builds        json.RawMessage    `json:"builds"`
	Parameters    []jenkinsParameter `json:"parameters"`
	CanBuild      bool               `json:"can_build"`
	CanBuildError string             `json:"can_build_error,omitempty"`
}

func (h *jenkinsReadHost) readJobView(ctx context.Context, remote jenkinsReadTarget, auth jenkinsReadCredentials,
	worker spa.VerifiedFirstPartyWorker, q jenkinsBuildRead,
) (jenkinsJobView, error) {
	view := jenkinsJobView{Builds: json.RawMessage("[]"), Parameters: []jenkinsParameter{}}
	probe := func() {
		raw, err := remote.get(ctx, remote.jobURL(q.jobPath, ""), auth, "build permission probe")
		view.CanBuild = err == nil && bytes.Contains(raw, []byte("build?delay=0"))
		if err != nil {
			view.CanBuildError = jenkinsReadErrorDetail(err)
		}
	}
	if q.probeOnly {
		probe()
		return view, nil
	}

	type buildsResult struct {
		rows json.RawMessage
		err  error
	}
	builds := make(chan buildsResult, 1)
	go func() {
		raw, err := remote.get(ctx, remote.jobURL(q.jobPath+"api/json", jenkinsBuildsTree), auth, "build list")
		if err != nil {
			builds <- buildsResult{err: err}
			return
		}
		failed := core.Error{Kind: core.Upstream, Detail: "The installed CI worker could not decode the Jenkins build list."}
		result, err := h.projectBuildRead(ctx, worker, "list_builds", raw, '[', failed)
		builds <- buildsResult{result, err}
	}()

	type parametersResult struct {
		defs []jenkinsParameter
		err  error
	}
	parameters := make(chan parametersResult, 1)
	go func() {
		raw, err := remote.get(ctx, remote.jobURL(q.jobPath+"api/json", jenkinsParametersTree), auth, "job parameters")
		if err != nil {
			parameters <- parametersResult{err: err}
			return
		}
		defs, err := parseJenkinsParameters(raw)
		parameters <- parametersResult{defs, err}
	}()

	probe()
	list, defs := <-builds, <-parameters
	if list.err != nil {
		return view, list.err
	}
	if defs.err != nil {
		return view, defs.err
	}
	view.Builds, view.Parameters = list.rows, defs.defs
	return view, nil
}

func (h *jenkinsReadHost) projectBuildRead(ctx context.Context, worker spa.VerifiedFirstPartyWorker, op string, raw []byte, opening byte, failed error) (json.RawMessage, error) {
	if len(raw) > jenkinsWorkerFrame || !utf8.Valid(raw) {
		return nil, failed
	}
	return telemetry.MeasureResult(ctx, "plugin.ci."+op, func(ctx context.Context) (json.RawMessage, error) {
		return h.projectJenkinsWire(ctx, worker, jenkinsProjectionInput{op, string(raw)}, opening, failed)
	})
}

func jenkinsReadErrorDetail(err error) string {
	var problem core.Error
	if errors.As(err, &problem) {
		return problem.Detail
	}
	return "Couldn't read the Jenkins build view."
}
