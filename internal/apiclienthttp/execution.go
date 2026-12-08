package apiclienthttp

import (
	"encoding/json"
	"net/http"
	"otto/internal/apiclient"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/serdejson"
)

func executionRoute(rt route) bool {
	return rt.resource == "requests" && rt.action == "execute" || rt.resource == "automations" && (rt.action == "run" || rt.action == "runs") || rt.resource == "automation-runs" && rt.action == "cancel"
}

func executionSchema(saved bool) httpjson.Schema {
	if saved {
		return httpjson.Schema{Name: "RunSavedRequestReq", Fields: []httpjson.Field{
			field("environment_id", httpjson.String, false, true), field("vars", httpjson.Value, false, true), field("timeout_ms", serdejson.Uint64, false, true),
			field("confirm", httpjson.Bool, false, false), field("confirm_new_host", httpjson.Bool, false, false), field("shape", httpjson.String, false, true), field("decode_jwt", httpjson.Bool, false, true),
		}}
	}
	dataset := field("dataset", httpjson.Array, false, false)
	dataset.Element = &httpjson.Field{Kind: serdejson.Map, Element: &httpjson.Field{Kind: serdejson.Value}}
	return httpjson.Schema{Name: "StartApiAutomationRunReq", Fields: []httpjson.Field{field("environment_id", httpjson.String, false, true), field("stop_on_failure", httpjson.Bool, false, false), dataset}}
}

func executionDecode(w http.ResponseWriter, r *http.Request, saved, optional bool, target any) bool {
	var fields map[string]json.RawMessage
	var ok bool
	if optional {
		fields, ok = httpjson.OptionalDecode(w, r, executionSchema(saved))
	} else {
		fields, ok = httpjson.Decode(w, r, executionSchema(saved))
	}
	if !ok {
		return false
	}
	if fields == nil {
		return true
	}
	raw, err := json.Marshal(fields)
	if err == nil {
		err = json.Unmarshal(raw, target)
	}
	if err != nil {
		httpjson.Text(w, 422, "Failed to deserialize the JSON body into the target type: "+err.Error())
		return false
	}
	return true
}

func executionActor(r *http.Request, authn auth.Context) apiclient.Actor {
	provenance := requestProvenance(r)
	return apiclient.Actor{UserID: authn.EffectiveUser.ID, Agent: isAgentCredential(authn, provenance), Provenance: &provenance}
}

func (h *handler) serveExecution(w http.ResponseWriter, r *http.Request, rt route, authn auth.Context) {
	var saved apiclient.RunSavedRequestReq
	var options apiclient.StartApiAutomationRunReq
	if rt.resource == "requests" {
		if !executionDecode(w, r, true, false, &saved) {
			return
		}
	} else if rt.resource == "automations" {
		if !executionDecode(w, r, false, rt.action == "run", &options) {
			return
		}
	}
	// Source Json/Optional<Json> extraction finishes before require_ws_role;
	// global credential/feature checks and Path extraction ran in ServeHTTP.
	if err := h.o.Policy.Workspace(r.Context(), authn, rt.wid, auth.Editor); err != nil {
		problem(w, r, err)
		return
	}
	actor := executionActor(r, authn)
	if rt.resource == "requests" {
		value, err := h.executor.RunSaved(r.Context(), rt.wid, rt.id, actor, saved)
		respond(w, r, value, err)
		return
	}
	engine := h.o.Automations
	if engine == nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(core.Problem{Code: "upstream", Message: "upstream: API automation execution is not configured"})
		return
	}
	switch {
	case rt.resource == "automation-runs":
		value, err := engine.Cancel(r.Context(), rt.wid, rt.id)
		respond(w, r, value, err)
	case rt.action == "run":
		value, err := engine.Run(r.Context(), rt.wid, rt.id, actor, options)
		respond(w, r, value, err)
	default:
		value, err := engine.Start(r.Context(), rt.wid, rt.id, actor, options)
		respond(w, r, value, err)
	}
}
