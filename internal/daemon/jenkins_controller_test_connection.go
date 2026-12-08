package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"otto/internal/core"
	"otto/internal/telemetry"
)

type jenkinsTestProof string

const (
	jenkinsYes     jenkinsTestProof = "yes"
	jenkinsNo      jenkinsTestProof = "no"
	jenkinsUnknown jenkinsTestProof = "unknown"
)

type jenkinsTestUser struct {
	ID       string `json:"id"`
	FullName string `json:"full_name"`
}

type jenkinsTestPermissions struct {
	Read       jenkinsTestProof `json:"read"`
	Build      jenkinsTestProof `json:"build"`
	Replay     jenkinsTestProof `json:"replay"`
	Administer jenkinsTestProof `json:"administer"`
}

type jenkinsTestPlugins struct {
	GraphView jenkinsTestProof `json:"graph_view"`
	StageView jenkinsTestProof `json:"stage_view"`
}

type jenkinsConnectionTest struct {
	OK          bool                   `json:"ok"`
	LatencyMS   int64                  `json:"latency_ms"`
	Message     string                 `json:"message"`
	Problem     string                 `json:"problem,omitempty"`
	Version     string                 `json:"version,omitempty"`
	User        *jenkinsTestUser       `json:"user,omitempty"`
	Permissions jenkinsTestPermissions `json:"permissions"`
	Plugins     jenkinsTestPlugins     `json:"plugins"`
	ProbeJob    string                 `json:"probe_job,omitempty"`
}

func (h *jenkinsReadHost) testController(c *gin.Context) {
	ctx, cancel := context.WithCancel(c.Request.Context())
	defer cancel()
	stop := context.AfterFunc(h.ctx, cancel)
	defer stop()
	if h.ctx.Err() != nil || ctx.Err() != nil {
		return
	}
	item, err := h.controller(ctx, c.Param("id"))
	if err != nil {
		WriteProblem(c.Writer, err)
		return
	}
	select {
	case h.jobReads <- struct{}{}:
		defer func() { <-h.jobReads }()
	case <-ctx.Done():
		return
	default:
		WriteProblem(c.Writer, core.Error{Kind: core.Upstream, Detail: "Jenkins reads are busy. Retry shortly."})
		return
	}
	result, _ := telemetry.MeasureResult(ctx, "plugin.ci.controller_test", func(ctx context.Context) (jenkinsConnectionTest, error) {
		return h.testSavedController(ctx, item), nil
	})
	writeJSON(c.Writer, c.Request, http.StatusOK, result)
}

type jenkinsProbeReply struct {
	status int
	body   []byte
	header http.Header
}

func (remote jenkinsReadTarget) probe(ctx context.Context, target *url.URL, auth jenkinsReadCredentials, body bool) (jenkinsProbeReply, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	res, err := remote.startGET(ctx, target, auth)
	if err != nil {
		return jenkinsProbeReply{}, err
	}
	defer res.Body.Close()
	reply := jenkinsProbeReply{status: res.StatusCode, header: res.Header}
	if body && reply.ok() {
		reply.body, err = readJenkinsResponseBody(res.Body, "connection test")
	}
	return reply, err
}

func (reply jenkinsProbeReply) ok() bool { return reply.status >= 200 && reply.status < 300 }

func (reply jenkinsProbeReply) presence() jenkinsTestProof {
	if reply.ok() {
		return jenkinsYes
	}
	if reply.status == http.StatusNotFound {
		return jenkinsNo
	}
	return jenkinsUnknown
}

func (h *jenkinsReadHost) testSavedController(ctx context.Context, controller jenkinsSavedController) jenkinsConnectionTest {
	started := time.Now()
	result := jenkinsConnectionTest{
		Permissions: jenkinsTestPermissions{jenkinsUnknown, jenkinsUnknown, jenkinsUnknown, jenkinsUnknown},
		Plugins:     jenkinsTestPlugins{jenkinsUnknown, jenkinsUnknown},
	}
	fail := func(problem, message string) jenkinsConnectionTest {
		result.LatencyMS = time.Since(started).Milliseconds()
		result.Problem, result.Message = problem, message
		return result
	}
	remote, err := h.jenkinsReadTarget(controller)
	if err != nil {
		return fail("refused", jenkinsReadErrorDetail(err))
	}
	auth, err := h.jenkinsCredentials(controller)
	if err != nil {
		return fail("auth", jenkinsReadErrorDetail(err))
	}
	root, err := remote.probe(ctx, remote.jobURL("api/json", "_class"), auth, true)
	if err != nil {
		problem := "unreachable"
		if root.status != 0 {
			problem = "upstream"
		}
		var detail core.Error
		if errors.As(err, &detail) {
			switch detail.Kind {
			case core.Invalid:
				problem = "refused"
			case core.PayloadTooLarge:
				problem = "too_large"
			}
		}
		return fail(problem, jenkinsReadErrorDetail(err))
	}
	if !root.ok() {
		problem := "upstream"
		switch {
		case root.status == http.StatusUnauthorized:
			problem = "auth"
		case root.status == http.StatusForbidden:
			problem = "permission"
		case root.status == http.StatusNotFound:
			problem = "not_found"
		case root.status >= 300 && root.status < 400:
			problem = "redirected"
		}
		return fail(problem, jenkinsReadErrorDetail(jenkinsReadUpstreamError(root.status, "connection test")))
	}
	result.OK, result.LatencyMS = true, time.Since(started).Milliseconds()
	result.Permissions.Read = jenkinsYes
	safeText := func(value string) string {
		if auth.token == "" {
			return value
		}
		return strings.ReplaceAll(value, auth.token, "[redacted]")
	}
	result.Version = safeText(root.header.Get("X-Jenkins"))

	var wave sync.WaitGroup
	var job jenkinsConnectionProbeJob
	wave.Go(func() {
		res, err := remote.probe(ctx, remote.jobURL("me/api/json", "id,fullName"), auth, true)
		if err != nil || !res.ok() {
			return
		}
		var user struct {
			ID       *string `json:"id"`
			FullName string  `json:"fullName"`
		}
		if json.Unmarshal(res.body, &user) == nil {
			id := auth.username
			if user.ID != nil {
				id = *user.ID
			}
			result.User = &jenkinsTestUser{safeText(id), safeText(user.FullName)}
		}
	})
	wave.Go(func() {
		res, err := remote.probe(ctx, remote.jobURL("pluginManager/api/json", "plugins[shortName]"), auth, false)
		switch {
		case err == nil && res.ok():
			result.Permissions.Administer = jenkinsYes
		case err == nil && res.status == http.StatusForbidden:
			result.Permissions.Administer = jenkinsNo
		}
	})
	wave.Go(func() {
		job = h.connectionProbeJob(ctx, remote, auth)
	})
	wave.Wait()

	if job.FullName != "" {
		result.ProbeJob = safeText(job.FullName)
		h.probeConnectionJob(ctx, remote, auth, job, &result)
	}
	version, who := result.Version, safeText(auth.username)
	if version == "" {
		version = "(version hidden)"
	}
	if result.User != nil {
		who = result.User.ID
	}
	enabled := make([]string, 0, 4)
	for _, check := range []struct {
		name  string
		proof jenkinsTestProof
	}{{"read", result.Permissions.Read}, {"build", result.Permissions.Build},
		{"replay", result.Permissions.Replay}, {"administer", result.Permissions.Administer}} {
		if check.proof == jenkinsYes {
			enabled = append(enabled, check.name)
		}
	}
	result.Message = fmt.Sprintf("Connected to Jenkins %s as %s. It may: %s.", version, who, strings.Join(enabled, ", "))
	return result
}

type jenkinsConnectionProbeJob struct {
	FullName  string                      `json:"full_name"`
	Kind      string                      `json:"kind"`
	LastBuild *struct{ Number uint64 }    `json:"last_build"`
	Children  []jenkinsConnectionProbeJob `json:"children"`
}

func (h *jenkinsReadHost) connectionProbeJob(ctx context.Context, remote jenkinsReadTarget, auth jenkinsReadCredentials) jenkinsConnectionProbeJob {
	worker, err := h.selectedCIWorker()
	if err != nil {
		return jenkinsConnectionProbeJob{}
	}
	q := jenkinsTreeQuery{depth: 2, limit: jenkinsMaxJobs}
	target, err := q.target(remote.base)
	if err != nil {
		return jenkinsConnectionProbeJob{}
	}
	res, err := remote.probe(ctx, target, auth, true)
	if err != nil || !res.ok() {
		return jenkinsConnectionProbeJob{}
	}
	page, err := h.projectJobPage(ctx, worker, res.body, q)
	var jobs []jenkinsConnectionProbeJob
	if err != nil || json.Unmarshal(page.Jobs, &jobs) != nil {
		return jenkinsConnectionProbeJob{}
	}
	var fallback jenkinsConnectionProbeJob
	var find func([]jenkinsConnectionProbeJob) jenkinsConnectionProbeJob
	find = func(nodes []jenkinsConnectionProbeJob) jenkinsConnectionProbeJob {
		for _, node := range nodes {
			if (node.Kind == "pipeline" || node.Kind == "freestyle") && node.FullName != "" {
				if node.LastBuild != nil {
					return node
				}
				if fallback.FullName == "" {
					fallback = node
				}
			}
			if chosen := find(node.Children); chosen.FullName != "" {
				return chosen
			}
		}
		return jenkinsConnectionProbeJob{}
	}
	if chosen := find(jobs); chosen.FullName != "" {
		return chosen
	}
	return fallback
}

func (h *jenkinsReadHost) probeConnectionJob(ctx context.Context, remote jenkinsReadTarget, auth jenkinsReadCredentials,
	job jenkinsConnectionProbeJob, result *jenkinsConnectionTest,
) {
	path, err := jenkinsEscapedJobPath(job.FullName)
	if err != nil || path == "" {
		return
	}
	var wave sync.WaitGroup
	wave.Go(func() {
		res, err := remote.probe(ctx, remote.jobURL(path, ""), auth, true)
		if err == nil && res.ok() {
			result.Permissions.Build = jenkinsNo
			if bytes.Contains(res.body, []byte(`build?delay=0sec"`)) {
				result.Permissions.Build = jenkinsYes
			}
		}
	})
	if job.LastBuild != nil {
		build := path + strconv.FormatUint(job.LastBuild.Number, 10) + "/"
		wave.Go(func() {
			res, err := remote.probe(ctx, remote.jobURL(build+"replay/", ""), auth, true)
			switch {
			case err != nil:
			case res.ok() && bytes.Contains(res.body, []byte(`action="run"`)):
				result.Permissions.Replay = jenkinsYes
			case res.ok(), res.status == http.StatusNotFound, res.status == http.StatusForbidden:
				result.Permissions.Replay = jenkinsNo
			}
		})
		wave.Go(func() {
			res, _ := remote.probe(ctx, remote.jobURL(build+"stages/tree", ""), auth, false)
			result.Plugins.GraphView = res.presence()
		})
		wave.Go(func() {
			res, _ := remote.probe(ctx, remote.jobURL(build+"wfapi/describe", ""), auth, false)
			result.Plugins.StageView = res.presence()
		})
	}
	wave.Wait()
	if result.Plugins.GraphView == jenkinsYes {
		h.builds.rememberStageSource(remote.base.String(), "stage_graph")
	} else if result.Plugins.GraphView == jenkinsNo && result.Plugins.StageView == jenkinsYes {
		h.builds.rememberStageSource(remote.base.String(), "stage_view")
	}
}
