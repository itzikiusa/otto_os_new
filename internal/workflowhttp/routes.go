package workflowhttp

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"otto/internal/auth"
	"otto/internal/cadence"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/httpjson"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"otto/internal/telemetry"
	"otto/internal/workflows"
	"strconv"
	"strings"
	"time"
)

func (h *Handler) register() {
	h.add("GET", "/workflows/node-types", func(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
		write(w, r, 200, workflows.Catalog())
	})
	h.add("GET", "/workflows/templates", func(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
		write(w, r, 200, workflows.Templates())
	})
	h.add("GET", "/workspaces/{wid}/workflows", func(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
		if e := h.o.Policy.Workspace(r.Context(), a, p["wid"], auth.Viewer); e != nil {
			problem(w, r, e)
			return
		}
		v, e := h.o.Store.List(r.Context(), p["wid"])
		result(w, r, v, e)
	})
	h.add("POST", "/workspaces/{wid}/workflows", h.create)
	h.add("POST", "/workspaces/{wid}/workflows/from-template", h.fromTemplate)
	h.add("POST", "/workspaces/{wid}/workflows/generate", h.generate)
	h.add("GET", "/workflows/{id}", func(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
		v, ok := h.workflow(w, r, a, p["id"], auth.Viewer)
		if ok {
			write(w, r, 200, v)
		}
	})
	h.add("PATCH", "/workflows/{id}", h.update)
	h.add("DELETE", "/workflows/{id}", func(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
		if _, ok := h.workflow(w, r, a, p["id"], auth.Editor); !ok {
			return
		}
		if e := h.o.Store.Delete(r.Context(), p["id"]); e != nil {
			problem(w, r, e)
		} else {
			w.WriteHeader(204)
		}
	})
	h.add("GET", "/workflows/{id}/versions", h.versions)
	h.add("GET", "/workflows/{id}/versions/{v}", h.version)
	h.add("POST", "/workflows/{id}/versions/{v}/restore", h.restore)
	h.add("POST", "/workflows/{id}/run", h.start)
	h.add("POST", "/workflows/{id}/validate", func(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
		b, ok := body(w, r, workflows.ParseValidateRequest, false)
		if !ok {
			return
		}
		wf, ok := h.workflow(w, r, a, p["id"], auth.Viewer)
		if !ok {
			return
		}
		g := wf.Graph
		if b.Graph != nil {
			g = *b.Graph
		}
		issues := append(workflows.Validate(g), workflows.SaveIssues(g)...)
		write(w, r, 200, map[string]any{"valid": len(issues) == 0, "issues": issues})
	})
	h.add("POST", "/workflows/{id}/triggers/preview", h.preview)
	h.add("GET", "/workflows/{id}/triggers", func(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
		if _, ok := h.workflow(w, r, a, p["id"], auth.Viewer); !ok {
			return
		}
		v, e := h.o.Triggers.List(r.Context(), p["id"])
		result(w, r, v, e)
	})
	h.add("POST", "/workflows/{id}/triggers", h.createTrigger)
	h.add("PATCH", "/workflow-triggers/{id}", h.updateTrigger)
	h.add("DELETE", "/workflow-triggers/{id}", h.deleteTrigger)
	h.add("GET", "/workflows/{id}/runs", h.runs)
	h.add("GET", "/workspaces/{wid}/workflow-runs", h.runHistory)
	h.add("GET", "/workspaces/{wid}/workflow-runs/active", func(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
		if e := h.o.Policy.Workspace(r.Context(), a, p["wid"], auth.Viewer); e != nil {
			problem(w, r, e)
			return
		}
		v, e := h.o.Store.ListActiveRuns(r.Context(), p["wid"])
		result(w, r, v, e)
	})
	h.add("GET", "/workflow-runs/{id}", h.getRun)
	h.add("POST", "/workflow-runs/{id}/steer", h.steer)
	h.add("GET", "/workflow-runs/{id}/progress", h.progress)
	h.add("GET", "/workflow-runs/{id}/checkpoints", h.checkpoints)
	h.add("GET", "/workflow-runs/{id}/checkpoints/{node_id}", h.checkpointDetail)
	h.add("GET", "/workflow-runs/{id}/nodes/{node_id}", h.nodeDetail)
	h.add("GET", "/workflow-runs/{id}/context/browse", h.browse)
	h.add("GET", "/workflow-runs/{id}/context/read", h.read)
	h.add("POST", "/workflow-runs/{id}/cancel", h.cancel)
	h.add("POST", "/workflow-runs/{id}/pause", h.pause)
	h.add("POST", "/workflow-runs/{id}/resume", h.resume)
	h.add("POST", "/workflow-runs/{id}/retry-node", h.retry)
	h.add("POST", "/workflow-runs/{id}/nodes/{node_id}/skip", h.skipStep)
	h.add("POST", "/workflow-runs/{id}/approve", h.approve)
	h.add("POST", "/workflows/{id}/webhook/{token}", h.webhook)
	h.routes[len(h.routes)-1].public = true
}
func (h *Handler) create(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	b, ok := body(w, r, workflows.ParseCreateRequest, false)
	if !ok {
		return
	}
	if e := h.o.Policy.Workspace(r.Context(), a, p["wid"], auth.Editor); e != nil {
		problem(w, r, e)
		return
	}
	name := strings.TrimSpace(b.Name)
	if name == "" {
		problem(w, r, invalid("name must not be empty"))
		return
	}
	g := workflows.Graph{Nodes: []workflows.Node{}, Edges: []workflows.Edge{}}
	if b.Graph != nil {
		g = *b.Graph
	}
	v, e := h.o.Store.Create(r.Context(), p["wid"], name, zeroString(b.Description), zeroString(b.Instructions), g, a.EffectiveUser.ID)
	result(w, r, v, e)
}
func (h *Handler) fromTemplate(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	b, ok := body(w, r, workflows.ParseFromTemplateRequest, false)
	if !ok {
		return
	}
	if e := h.o.Policy.Workspace(r.Context(), a, p["wid"], auth.Editor); e != nil {
		problem(w, r, e)
		return
	}
	for _, t := range workflows.Templates() {
		if t.ID == b.TemplateID {
			name := strings.TrimSpace(zeroString(b.Name))
			if name == "" {
				name = t.Name
			}
			v, e := h.o.Store.Create(r.Context(), p["wid"], name, t.Description, t.Instructions, t.Graph, a.EffectiveUser.ID)
			result(w, r, v, e)
			return
		}
	}
	problem(w, r, notfound("template"))
}
func (h *Handler) update(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	b, ok := body(w, r, workflows.ParseUpdateRequest, false)
	if !ok {
		return
	}
	if b.Graph != nil && !Human(a) {
		problem(w, r, forbidden(graphWriteRefused))
		return
	}
	wf, ok := h.workflow(w, r, a, p["id"], auth.Editor)
	if !ok {
		return
	}
	if b.OnRestart != nil && *b.OnRestart != "resume" && *b.OnRestart != "fail" {
		problem(w, r, invalid("on_restart must be 'resume' or 'fail', got '"+*b.OnRestart+"'"))
		return
	}
	if b.Graph != nil {
		if b.ExpectedVersion != nil && *b.ExpectedVersion != wf.Version {
			problem(w, r, core.Error{Kind: core.Conflict, Detail: "workflow changed elsewhere (now version " + strconv.FormatInt(wf.Version, 10) + ")"})
			return
		}
		if err := workflows.EnsureSavable(*b.Graph); err != nil {
			problem(w, r, err)
			return
		}
	}
	v, e := h.o.Store.Publish(r.Context(), p["id"], workflows.PublishPatch{Name: b.Name, Description: b.Description, Instructions: b.Instructions, Graph: b.Graph, OnRestart: b.OnRestart, ExpectedVersion: b.ExpectedVersion, Note: "edited", Actor: &a.EffectiveUser.ID})
	result(w, r, v, e)
}
func versionPath(w http.ResponseWriter, p map[string]string) (int64, bool) {
	raw := p["v"]
	n, e := strconv.ParseInt(raw, 10, 64)
	if e != nil {
		httpjson.Text(w, 400, "Invalid URL: Cannot parse value at index 1 with value `"+raw+"` to a `i64`")
		return 0, false
	}
	p["v"] = strconv.FormatInt(n, 10)
	return n, true
}
func (h *Handler) versions(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	q, ok := query(w, r)
	if !ok {
		return
	}
	summary, ok := qbool(w, q, "summary")
	if !ok {
		return
	}
	limit, ok := qint(w, q, "limit", 50)
	if !ok {
		return
	}
	before, ok := qint(w, q, "before_version", 0)
	if !ok {
		return
	}
	if _, ok = h.workflow(w, r, a, p["id"], auth.Viewer); !ok {
		return
	}
	n := int64(50)
	if limit != nil {
		n = *limit
	}
	if summary {
		v, e := h.o.Store.VersionSummaries(r.Context(), p["id"], before, n)
		result(w, r, v, e)
	} else {
		v, e := h.o.Store.VersionPage(r.Context(), p["id"], before, n)
		result(w, r, v, e)
	}
}
func (h *Handler) version(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	v, ok := versionPath(w, p)
	if !ok {
		return
	}
	if _, ok = h.workflow(w, r, a, p["id"], auth.Viewer); !ok {
		return
	}
	ver, e := h.o.Store.GetVersion(r.Context(), p["id"], v)
	if e == nil && ver == nil {
		e = notfound("version " + p["v"])
	}
	result(w, r, ver, e)
}
func (h *Handler) restore(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	v, ok := versionPath(w, p)
	if !ok {
		return
	}
	b, ok := body(w, r, workflows.ParseRestoreRequest, true)
	if !ok {
		return
	}
	if !Human(a) {
		problem(w, r, forbidden(graphWriteRefused))
		return
	}
	wf, ok := h.workflow(w, r, a, p["id"], auth.Editor)
	if !ok {
		return
	}
	ver, e := h.o.Store.GetVersion(r.Context(), p["id"], v)
	if e != nil {
		problem(w, r, e)
		return
	}
	if ver == nil {
		problem(w, r, notfound("version "+p["v"]))
		return
	}
	note := "restored from v" + p["v"]
	if b.Note != nil {
		note = *b.Note
	}
	expectedVersion := b.ExpectedVersion
	if expectedVersion == nil {
		expectedVersion = &wf.Version
	}
	out, e := h.o.Store.Publish(r.Context(), p["id"], workflows.PublishPatch{
		Graph: &ver.Graph, Instructions: &ver.Instructions, OnRestart: &ver.OnRestart,
		Note: note, Actor: &a.EffectiveUser.ID, ExpectedVersion: expectedVersion,
		SnapshotLabels: &workflows.SnapshotLabels{Name: ver.Name, Description: ver.Description},
	})
	result(w, r, out, e)
}
func (h *Handler) start(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	b, ok := body(w, r, workflows.ParseRunRequest, false)
	if !ok {
		return
	}
	wf, ok := h.workflow(w, r, a, p["id"], auth.Editor)
	if !ok {
		return
	}
	if b.ExpectedVersion != nil && *b.ExpectedVersion != wf.Version {
		problem(w, r, workflows.RunVersionConflict())
		return
	}
	if b.StartNode != nil && len(workflows.ApprovalAncestors(wf.Graph, *b.StartNode)) > 0 && !Human(a) {
		problem(w, r, forbidden(approvalSkipRefused))
		return
	}
	if e := workflows.EnsureValid(wf.Graph); e != nil {
		problem(w, r, e)
		return
	}
	found := b.StartNode == nil
	for _, n := range wf.Graph.Nodes {
		found = found || (b.StartNode != nil && n.ID == *b.StartNode)
	}
	if !found || b.OnlyNode && b.StartNode == nil {
		problem(w, r, invalid("Select an existing start step for a partial run"))
		return
	}
	ws, e := h.o.Workspaces.Get(r.Context(), wf.WorkspaceID)
	if e != nil {
		problem(w, r, e)
		return
	}
	raw, e := workflows.SanitizeInput(b.Input, false, nil)
	if e == nil {
		e = h.location(r.Context(), ws, raw, a.EffectiveUser.IsRoot && Human(a))
	}
	if e == nil {
		raw, e = workflows.SeedReviewMode(raw, b.ReviewMode)
	}
	if e != nil {
		problem(w, r, e)
		return
	}
	out, e := h.o.Service.Start(r.Context(), workflows.StartRequest{
		WorkflowID: wf.ID, WorkspaceID: wf.WorkspaceID, CreatedBy: &a.EffectiveUser.ID,
		Input: raw, Scope: workflows.RunScope{StartNode: b.StartNode, OnlyNode: b.OnlyNode},
		Observation: telemetry.CaptureDeferredSpan(r.Context(), "workflows.run"), ValidatedVersion: &wf.Version,
	})
	result(w, r, out, e)
}
func (h *Handler) runs(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	q, ok := query(w, r)
	if !ok {
		return
	}
	summary, ok := qbool(w, q, "summary")
	if !ok {
		return
	}
	if _, ok = h.workflow(w, r, a, p["id"], auth.Viewer); !ok {
		return
	}
	if summary {
		v, e := h.o.Progress.RunSummaries(r.Context(), p["id"])
		result(w, r, v, e)
	} else {
		v, e := h.o.Store.ListRuns(r.Context(), p["id"])
		result(w, r, v, e)
	}
}
func (h *Handler) getRun(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	v, ok := h.run(w, r, a, p["id"], auth.Viewer)
	if !ok {
		return
	}
	var e error
	v.Checkpoints, e = h.o.Store.Checkpoints(r.Context(), v.ID)
	v.SteeringQueued = h.o.Service.SteeringQueued(v.ID)
	h.contextDir(&v)
	result(w, r, v, e)
}
func (h *Handler) cancel(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	v, ok := h.run(w, r, a, p["id"], auth.Editor)
	if !ok {
		return
	}
	if v.Status == workflows.RunPending || v.Status == workflows.RunRunning {
		rev, e := h.o.Store.RequestCancel(r.Context(), v.ID)
		if e != nil {
			problem(w, r, e)
			return
		}
		if rev != nil {
			_, _ = h.o.Events.Publish(events.WorkflowRunUpdated{WorkspaceID: v.WorkspaceID, RunID: v.ID, Status: "canceled", Rev: *rev})
		}
	} else if e := h.o.Service.CancelHeld(r.Context(), v); e != nil {
		problem(w, r, e)
		return
	}
	out, e := h.o.Store.GetRun(r.Context(), v.ID)
	result(w, r, out, e)
}
func (h *Handler) pause(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	v, ok := h.run(w, r, a, p["id"], auth.Editor)
	if !ok {
		return
	}
	out, e := h.o.Service.Pause(r.Context(), v, a.EffectiveUser.ID, a.EffectiveUser.DisplayName)
	result(w, r, out, e)
}

func (h *Handler) resume(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	req, ok := body(w, r, workflows.ParseResumeRequest, false)
	if !ok {
		return
	}
	v, ok := h.run(w, r, a, p["id"], auth.Editor)
	if !ok {
		return
	}
	out, e := h.o.Service.ResumePaused(r.Context(), v.ID, req.Extend)
	result(w, r, out, e)
}

func (h *Handler) skipStep(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	run, ok := h.run(w, r, a, p["id"], auth.Editor)
	if !ok {
		return
	}
	e := h.o.Service.SkipStep(r.Context(), run.ID, p["node_id"])
	result(w, r, map[string]bool{"ok": true}, e)
}
func (h *Handler) retry(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	b, ok := body(w, r, workflows.ParseRetryNodeRequest, false)
	if !ok {
		return
	}
	v, ok := h.run(w, r, a, p["id"], auth.Editor)
	if !ok {
		return
	}
	active := func(v workflows.WorkflowRun) bool {
		return v.Status == workflows.RunRunning || v.Status == workflows.RunPending
	}
	if active(v) {
		problem(w, r, core.Error{Kind: core.Conflict, Detail: "run is still active — cancel it first or wait for it to finish"})
		return
	}
	for i := 0; i < 30 && h.o.Service.DriverAlive(v.ID); i++ {
		timer := time.NewTimer(100 * time.Millisecond)
		select {
		case <-r.Context().Done():
			timer.Stop()
			problem(w, r, r.Context().Err())
			return
		case <-timer.C:
		}
	}
	if h.o.Service.DriverAlive(v.ID) {
		problem(w, r, core.Error{Kind: core.Conflict, Detail: "the run is still stopping — try again in a few seconds"})
		return
	}
	v, e := h.o.Store.GetRun(r.Context(), v.ID)
	if e != nil {
		problem(w, r, e)
		return
	}
	if active(v) {
		problem(w, r, core.Error{Kind: core.Conflict, Detail: "run is still active — cancel it first or wait for it to finish"})
		return
	}
	node := strings.TrimSpace(b.NodeID)
	var target *workflows.NodeRunState
	for i := range v.Nodes {
		if v.Nodes[i].NodeID == node {
			target = &v.Nodes[i]
			break
		}
	}
	if target == nil {
		problem(w, r, notfound("run has no node '"+node+"'"))
		return
	}
	allowed := target.Status == workflows.NodeError
	if b.IncludeDownstream {
		allowed = target.Status != workflows.NodePending && target.Status != workflows.NodeRunning
	}
	if !allowed {
		status := strings.ToUpper(string(target.Status)[:1]) + string(target.Status)[1:]
		problem(w, r, invalid("step '"+node+"' ("+status+") can't be retried — only an errored step, or any settled step with include_downstream"))
		return
	}
	wf, e := h.o.Store.DefinitionForRun(r.Context(), v)
	if e != nil {
		problem(w, r, e)
		return
	}
	for _, gate := range workflows.ApprovalAncestors(wf.Graph, node) {
		approved := false
		for _, n := range v.Nodes {
			approved = approved || n.NodeID == gate && n.Status == workflows.NodeSuccess
		}
		if !approved && !Human(a) {
			problem(w, r, forbidden(approvalSkipRefused))
			return
		}
	}
	include := b.IncludeDownstream
	if !include {
		for id := range workflows.DescendantsInclusive(wf.Graph, node) {
			if id == node {
				continue
			}
			for _, n := range v.Nodes {
				if n.NodeID == id && n.Status == workflows.NodeSkipped && len(n.Logs) > 0 && n.Logs[0] == "skipped (upstream did not succeed)" {
					include = true
				}
			}
		}
	}
	out, e := h.o.Service.RetryNode(r.Context(), workflows.RetryRequest{RunID: v.ID, NodeID: node, IncludeDownstream: include, Replay: b.IncludeDownstream, Actor: &a.EffectiveUser.ID})
	result(w, r, out, e)
}
func (h *Handler) preview(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	b, ok := body(w, r, workflows.ParseCreateTriggerRequest, false)
	if !ok {
		return
	}
	if _, ok = h.workflow(w, r, a, p["id"], auth.Viewer); !ok {
		return
	}
	if e := workflows.ValidateTriggerSpec(b.Kind, b.Spec); e != nil {
		problem(w, r, e)
		return
	}
	next := []string{}
	if b.Kind == "schedule" {
		var m map[string]json.RawMessage
		_ = json.Unmarshal(b.Spec, &m)
		var z string
		_ = json.Unmarshal(m["timezone"], &z)
		cursor, e := chronotime.FromTime(h.o.Now())
		if e != nil {
			problem(w, r, e)
			return
		}
		for i := 0; i < 5; i++ {
			at := cadence.NextRun(b.Spec, cursor, cadence.TaskTZ(z))
			if at == nil {
				break
			}
			next = append(next, at.RFC3339())
			cursor = *at
		}
	}
	write(w, r, 200, map[string]any{"next_fire_times": next, "kind": b.Kind})
}
func (h *Handler) createTrigger(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	b, ok := body(w, r, workflows.ParseCreateTriggerRequest, false)
	if !ok {
		return
	}
	if _, ok = h.workflow(w, r, a, p["id"], auth.Editor); !ok {
		return
	}
	if b.Kind != "schedule" && b.Kind != "webhook" && b.Kind != "event" && b.Kind != "chat" {
		problem(w, r, invalid("trigger kind must be 'schedule', 'webhook', 'event', or 'chat'"))
		return
	}
	value, e := orderedjson.Decode(b.Spec)
	if e != nil {
		problem(w, r, e)
		return
	}
	spec, ok := value.(*orderedjson.Object)
	if !ok {
		spec = orderedjson.New()
	}
	if b.Kind == "webhook" {
		token, present := spec.Get("token")
		_, isString := token.(string)
		if !present || !isString {
			random := make([]byte, 32)
			if _, e := rand.Read(random); e != nil {
				problem(w, r, e)
				return
			}
			spec.Set("token", hex.EncodeToString(random))
		}
	}
	b.Spec, _ = orderedjson.Marshal(spec)
	if e := workflows.ValidateTriggerSpec(b.Kind, b.Spec); e != nil {
		problem(w, r, e)
		return
	}
	v, e := h.o.Triggers.Create(r.Context(), workflows.NewWorkflowTrigger{WorkflowID: p["id"], Kind: b.Kind, Spec: b.Spec, Enabled: b.Enabled}, &a.EffectiveUser.ID)
	result(w, r, v, e)
}
func (h *Handler) updateTrigger(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	b, ok := body(w, r, workflows.ParseUpdateTriggerRequest, false)
	if !ok {
		return
	}
	t, e := h.o.Triggers.Get(r.Context(), p["id"])
	if e != nil {
		problem(w, r, e)
		return
	}
	if _, ok = h.workflow(w, r, a, t.WorkflowID, auth.Editor); !ok {
		return
	}
	var spec *json.RawMessage
	if b.Spec != nil {
		if e = workflows.ValidateTriggerSpec(t.Kind, b.Spec); e != nil {
			problem(w, r, e)
			return
		}
		spec = &b.Spec
	}
	v, e := h.o.Triggers.Update(r.Context(), t.ID, spec, b.Enabled, &a.EffectiveUser.ID)
	result(w, r, v, e)
}
func (h *Handler) deleteTrigger(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	t, e := h.o.Triggers.Get(r.Context(), p["id"])
	if e != nil {
		problem(w, r, e)
		return
	}
	if _, ok := h.workflow(w, r, a, t.WorkflowID, auth.Editor); !ok {
		return
	}
	if e = h.o.Triggers.Delete(r.Context(), t.ID); e != nil {
		problem(w, r, e)
	} else {
		w.WriteHeader(204)
	}
}
func (h *Handler) webhook(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	raw, e := io.ReadAll(io.LimitReader(r.Body, httpjson.DefaultBodyLimit+1))
	if e != nil {
		httpjson.Text(w, 400, "Failed to buffer the request body: "+e.Error())
		return
	}
	if len(raw) > httpjson.DefaultBodyLimit {
		httpjson.Text(w, 413, "Failed to buffer the request body: length limit exceeded")
		return
	}
	tr, e := h.o.Triggers.FindWebhook(r.Context(), p["id"], p["token"])
	if e != nil {
		problem(w, r, core.Error{Kind: core.Unauthorized})
		return
	}
	wf, e := h.o.Store.Get(r.Context(), p["id"])
	if e != nil {
		problem(w, r, e)
		return
	}
	if _, pe := serdejson.ParseValue(raw); pe != nil {
		raw = []byte("null")
	}
	input, e := workflows.SanitizeInput(raw, true, tr.Spec)
	if e != nil {
		problem(w, r, e)
		return
	}
	v, e := h.o.Service.StartTrigger(r.Context(), tr, wf, input)
	if e == nil && v == nil {
		e = core.Error{Kind: core.Conflict, Detail: "a run of this workflow is already in progress — retry once it finishes"}
	}
	result(w, r, v, e)
}
func (h *Handler) approve(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	b, ok := body(w, r, workflows.ParseApprovalRequest, false)
	if !ok {
		return
	}
	if !Human(a) {
		problem(w, r, forbidden(humanRefused))
		return
	}
	v, ok := h.run(w, r, a, p["id"], auth.Editor)
	if !ok {
		return
	}
	var actor *string
	if b.Approved {
		actor = &a.EffectiveUser.ID
	}
	note := zeroString(b.Note)
	if b.Note == nil && !b.Approved {
		note = "rejected"
	}
	rev, e := h.o.Store.RecordApproval(r.Context(), v.ID, b.NodeID, actor, note, b.ExpectedDetailVersion)
	if e != nil {
		problem(w, r, e)
		return
	}
	_, _ = h.o.Events.Publish(events.WorkflowRunUpdated{WorkspaceID: v.WorkspaceID, RunID: v.ID, Status: "running", NodeID: &b.NodeID, Rev: rev})
	out := map[string]any{"approved": b.Approved, "note": b.Note}
	if b.Approved {
		out["approved_by"] = a.EffectiveUser.ID
	} else {
		out["rejected_by"] = a.EffectiveUser.ID
	}
	write(w, r, 200, out)
}
