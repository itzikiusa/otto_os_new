package runwithotto

import (
	"encoding/json"
	"net/http"
	"otto/internal/auth"
	"otto/internal/httpjson"
	"otto/internal/serdejson"
	"strings"
)

func decodeHTTPRun(w http.ResponseWriter, req *http.Request, launch bool) (LaunchRequest, ApproveRequest, bool) {
	schema := ApproveSchema()
	if launch {
		schema = LaunchSchema()
	}
	fields, ok := httpjson.Decode(w, req, schema)
	if !ok {
		return LaunchRequest{}, ApproveRequest{}, false
	}
	raw, _ := json.Marshal(fields)
	var l LaunchRequest
	var a ApproveRequest
	var e *serdejson.Error
	if launch {
		l, e = ParseLaunchRequest(raw)
	} else {
		a, e = ParseApproveRequest(raw)
	}
	if e != nil {
		status, prefix := 400, "Failed to parse the request body as JSON: "
		if e.Category == serdejson.Data {
			status, prefix = 422, "Failed to deserialize the JSON body into the target type: "
		}
		httpjson.Text(w, status, prefix+e.Error())
		return l, a, false
	}
	return l, a, true
}
func (h *HTTPHandler) dispatch(w http.ResponseWriter, req *http.Request, a auth.Context, action string, p map[string]string) {
	ctx := req.Context()
	runtime := h.o.Runtime
	repo := runtime.o.Service.repo
	var launch LaunchRequest
	var approve ApproveRequest
	if action == "launch" || action == "approve" {
		var ok bool
		launch, approve, ok = decodeHTTPRun(w, req, action == "launch")
		if !ok {
			return
		}
	}
	query := ""
	if action == "detect" {
		var ok bool
		query, ok = runDetectQuery(w, req)
		if !ok {
			return
		}
	}
	role := auth.Editor
	if req.Method == "GET" || req.Method == "HEAD" {
		role = auth.Viewer
	}
	workspace := p["wid"]
	var run Run
	if workspace == "" {
		var err error
		run, err = repo.Get(ctx, p["id"])
		if err != nil {
			runProblem(w, err)
			return
		}
		workspace = run.WorkspaceID
	}
	if err := h.roles.Check(ctx, a.EffectiveUser, workspace, role); err != nil {
		runProblem(w, err)
		return
	}
	var result any
	var err error
	switch action {
	case "list":
		result, err = repo.ListByWorkspace(ctx, workspace, 200)
	case "get":
		result = run
	case "events":
		result, err = repo.ListEvents(ctx, run.ID)
	case "detect":
		var detected any
		if parsed := ParseSourceRef(query); parsed != nil {
			detected = map[string]any{"source_kind": string(parsed.Kind), "source_ref": parsed.Ref, "url": parsed.URL}
		}
		result = map[string]any{"detected": detected}
	case "launch":
		result, err = runtime.Launch(ctx, workspace, a.EffectiveUser.ID, OriginUI, LaunchOrigin{}, launch)
	case "approve":
		who := a.EffectiveUser.DisplayName
		if strings.TrimSpace(who) == "" {
			who = a.EffectiveUser.ID
		}
		result, err = runtime.Approve(ctx, run.ID, approve, who)
	case "cancel":
		result, err = runtime.Cancel(ctx, run.ID)
	case "open-pr":
		result, err = runtime.OpenPR(ctx, run.ID)
	}
	if err != nil {
		runProblem(w, err)
		return
	}
	runJSON(w, 200, result)
}
