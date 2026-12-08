package producthttp

import (
	"encoding/json"
	"net/http"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/product"
)

var launcherRoutes = []route{
	{"/api/v1/workspaces/{ws}/product/stories/{sid}/analyze", "launch-analysis", "POST"},
	{"/api/v1/workspaces/{ws}/product/stories/{sid}/rewrite", "launch-rewrite", "POST"},
	{"/api/v1/workspaces/{ws}/product/stories/{sid}/testcases/generate", "launch-tests", "POST"},
	{"/api/v1/workspaces/{ws}/product/stories/{sid}/plan/generate", "launch-plan", "POST"},
}
var recognizedRoutes = func() []route { out := append([]route(nil), routes...); return append(out, launcherRoutes...) }()

func (h *Handler) launch(w http.ResponseWriter, r *http.Request, a auth.Context, name string, p map[string]string) {
	schema := product.RewriteLaunchRequestSchema()
	switch name {
	case "launch-analysis":
		schema = product.AnalyzeLaunchRequestSchema()
	case "launch-tests":
		schema = product.GenerateTestsLaunchRequestSchema()
	case "launch-plan":
		schema = product.GeneratePlanLaunchRequestSchema()
	}
	var fields map[string]json.RawMessage
	var ok bool
	if name == "launch-analysis" {
		fields, ok = httpjson.Decode(w, r, schema)
	} else {
		fields, ok = httpjson.OptionalDecode(w, r, schema)
	}
	if !ok {
		return
	}
	provider, model, cwd, focus := httpjson.StringField(fields, "provider"), httpjson.StringField(fields, "model"), httpjson.StringField(fields, "cwd"), httpjson.StringField(fields, "focus")
	var e error
	switch name {
	case "launch-rewrite":
		e = h.o.Launcher.Rewrite(r.Context(), a.EffectiveUser, p["ws"], p["sid"], product.RewriteLaunchRequest{Provider: provider, Model: model, CWD: cwd, Focus: focus})
	case "launch-tests":
		e = h.o.Launcher.GenerateTests(r.Context(), a.EffectiveUser, p["ws"], p["sid"], product.RewriteLaunchRequest{Provider: provider, Model: model, CWD: cwd, Focus: focus})
	case "launch-plan":
		var providers []string
		if raw, exists := fields["providers"]; exists {
			if err := json.Unmarshal(raw, &providers); err != nil {
				problem(w, r, core.Error{Kind: core.Internal, Detail: "materialize validated planning providers"})
				return
			}
		}
		e = h.o.Launcher.GeneratePlan(r.Context(), a.EffectiveUser, p["ws"], p["sid"], product.PlanLaunchRequest{Provider: provider, Providers: providers, SummarizerProvider: httpjson.StringField(fields, "summarizer_provider"), Interactive: httpjson.BoolField(fields, "interactive"), Model: model, CWD: cwd, Focus: focus})
	case "launch-analysis":
		var agents []product.AnalyzeAgentRequest
		if raw, exists := fields["agents"]; exists {
			if err := json.Unmarshal(raw, &agents); err != nil {
				problem(w, r, core.Error{Kind: core.Internal, Detail: "materialize validated analysis agents"})
				return
			}
		}
		analysis, err := h.o.Launcher.Analyze(r.Context(), a.EffectiveUser, p["ws"], p["sid"], product.AnalyzeLaunchRequest{Agents: agents, SummarizerProvider: httpjson.StringField(fields, "summarizer_provider"), CWD: cwd, Focus: focus})
		if err != nil {
			problem(w, r, err)
			return
		}
		write(w, r, 200, analysis)
		return
	}
	if e != nil {
		problem(w, r, e)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}
