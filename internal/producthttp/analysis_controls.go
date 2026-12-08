package producthttp

import (
	"net/http"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/product"
	"otto/internal/serdejson"
)

var analysisReadWriteRoutes = []route{
	{"/api/v1/workspaces/{ws}/product/lenses", "control-lenses", "GET,HEAD"},
	{"/api/v1/workspaces/{ws}/product/stories/{sid}/plan", "control-save-plan", "POST"},
}
var analysisAgentRoutes = []route{
	{"/api/v1/product/analyses/{aid}/agents/{agent_id}/retry", "control-retry", "POST"},
	{"/api/v1/product/analyses/{aid}/agents/{agent_id}/stop", "control-stop", "POST"},
}
var analysisApprovalRoutes = []route{{"/api/v1/product/testcase-runs/{rid}/approve", "control-approve", "POST"}}

func (h *Handler) analysisControl(w http.ResponseWriter, r *http.Request, a auth.Context, name string, p map[string]string) {
	var e error
	switch name {
	case "control-lenses":
		if e = h.roles.Check(r.Context(), a.EffectiveUser, p["ws"], auth.Viewer); e == nil {
			write(w, r, 200, product.AnalysisLenses())
			return
		}
	case "control-save-plan":
		fields, ok := httpjson.Decode(w, r, serdejson.Schema{Name: "SavePlanReq", Fields: []serdejson.Field{{Name: "body_md", Kind: serdejson.String, Required: true}}})
		if !ok {
			return
		}
		if e = h.roles.Check(r.Context(), a.EffectiveUser, p["ws"], auth.Editor); e != nil {
			break
		}
		story, err := h.o.Repository.GetStory(r.Context(), p["sid"])
		if err != nil {
			e = err
			break
		}
		if story.WorkspaceID != p["ws"] {
			e = core.Error{Kind: core.NotFound, Detail: "story not found in workspace"}
			break
		}
		e = h.o.Service.SavePlan(r.Context(), story.ID, *httpjson.StringField(fields, "body_md"))
		if e == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
	case "control-retry":
		e = h.o.Launcher.RetryAnalysisAgent(r.Context(), a.EffectiveUser, p["aid"], p["agent_id"])
	case "control-stop":
		e = h.o.Launcher.StopAnalysisAgent(r.Context(), a.EffectiveUser, p["aid"], p["agent_id"])
	case "control-approve":
		run, err := h.o.Launcher.ApproveTestcaseRun(r.Context(), a.EffectiveUser, p["rid"], h.o.Improvement)
		if err == nil {
			write(w, r, 200, run)
			return
		}
		e = err
	}
	if e != nil {
		problem(w, r, e)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}
