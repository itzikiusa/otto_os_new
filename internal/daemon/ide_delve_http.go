package daemon

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/idedap"
)

const localDebugSessionsPath = "/api/v1/ide/debug/sessions"

var localDebugRoutes = []authRoute{
	{localDebugSessionsPath, []string{"GET", "POST"}},
	{localDebugSessionsPath + "/:id", []string{"GET"}},
	{localDebugSessionsPath + "/:id/events", []string{"GET"}},
	{localDebugSessionsPath + "/:id/command", []string{"POST"}},
	{localDebugSessionsPath + "/:id/variables", []string{"POST"}},
	{localDebugSessionsPath + "/:id/evaluate", []string{"POST"}},
	{localDebugSessionsPath + "/:id/breakpoints", []string{"PUT"}},
}

type localDebugHTTP struct {
	controller *localDebugController
}

type localDebugStartBody struct {
	Target struct {
		Kind            string   `json:"kind"`
		Root            string   `json:"root"`
		ConnectionID    string   `json:"connection_id"`
		AdditionalRoots []string `json:"additional_roots"`
		ProjectFolders  []string `json:"project_folders"`
	} `json:"target"`
	Language          string   `json:"language"`
	ConfigID          string   `json:"config_id"`
	ProjectFolders    []string `json:"project_folders"`
	BreakOnExceptions bool     `json:"break_on_exceptions"`
	ConfirmProd       bool     `json:"confirm_prod_targets"`
	Launch            struct {
		Program           string            `json:"program"`
		CWD               string            `json:"cwd"`
		Args              []string          `json:"args"`
		Env               map[string]string `json:"env"`
		EnvFile           string            `json:"env_file"`
		InheritShellEnv   *bool             `json:"inherit_shell_env"`
		SDKPath           string            `json:"sdk_path"`
		BuildFlags        []string          `json:"build_flags"`
		IsTest            bool              `json:"is_test"`
		TestName          string            `json:"test_name"`
		TestLine          uint32            `json:"test_line"`
		TestPath          []string          `json:"test_path"`
		AttachPort        uint16            `json:"attach_port"`
		AttachPID         uint32            `json:"attach_pid"`
		AttachProcessName string            `json:"attach_process_name"`
		CoreFile          string            `json:"core_file"`
	} `json:"launch"`
	Breakpoints []localDebugBreakpoint `json:"breakpoints"`
}

func (h localDebugHTTP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	actor, _ := r.Context().Value(resolvedFeatureKey{}).(auth.Context)
	if actor.EffectiveUser.ID == "" {
		WriteProblem(w, core.Error{Kind: core.Unauthorized})
		return
	}
	if actor.ManagedSessionID != nil || actor.MCPSessionID != nil || actor.MCPOnly || actor.MCPInternal || actor.Scope != nil || !auth.RootAuthority(r.Context(), actor.EffectiveUser) {
		WriteProblem(w, auth.RootRefusal(r.Context()))
		return
	}
	tail, ok := strings.CutPrefix(r.URL.EscapedPath(), localDebugSessionsPath)
	if !ok {
		WriteProblem(w, core.Error{Kind: core.NotFound, Detail: "unknown debugger route"})
		return
	}
	if tail == "" {
		switch r.Method {
		case http.MethodPost:
			h.start(w, r, actor)
		case http.MethodGet:
			sessions, err := h.controller.List(r.Context(), actor)
			if err != nil {
				WriteProblem(w, err)
				return
			}
			writeJSON(w, r, http.StatusOK, struct {
				Sessions []localDebugSnapshot `json:"sessions"`
			}{sessions})
		default:
			WriteProblem(w, core.Error{Kind: core.NotFound, Detail: "unknown debugger route"})
		}
		return
	}
	rawID, action, _ := strings.Cut(strings.TrimPrefix(tail, "/"), "/")
	id, err := url.PathUnescape(rawID)
	if err != nil || id == "" {
		WriteProblem(w, core.Error{Kind: core.NotFound, Detail: "unknown debugger session"})
		return
	}
	switch {
	case action == "" && r.Method == http.MethodGet:
		snapshot, err := h.controller.Snapshot(actor, id)
		writeLocalDebugSnapshot(w, r, snapshot, err)
	case action == "events" && r.Method == http.MethodGet:
		h.events(w, r, actor, id)
	case action == "command" && r.Method == http.MethodPost:
		h.command(w, r, actor, id)
	case action == "variables" && r.Method == http.MethodPost:
		h.variables(w, r, actor, id)
	case action == "evaluate" && r.Method == http.MethodPost:
		h.evaluate(w, r, actor, id)
	case action == "breakpoints" && r.Method == http.MethodPut:
		h.breakpoints(w, r, actor, id)
	default:
		WriteProblem(w, core.Error{Kind: core.NotFound, Detail: "unknown debugger route"})
	}
}

func (h localDebugHTTP) start(w http.ResponseWriter, r *http.Request, actor auth.Context) {
	var body localDebugStartBody
	if err := readLocalDebugBody(w, r, &body); err != nil {
		WriteProblem(w, err)
		return
	}
	launch := body.Launch
	if body.Target.Kind != "local" || body.Target.ConnectionID != "" || body.Language != "go" ||
		body.BreakOnExceptions || body.ConfirmProd ||
		launch.AttachPort != 0 || launch.AttachPID != 0 || launch.AttachProcessName != "" || launch.CoreFile != "" ||
		launch.EnvFile != "" || body.ConfigID == "" && launch.SDKPath != "" || len(launch.BuildFlags) > 0 ||
		launch.IsTest || launch.TestName != "" || launch.TestLine != 0 || len(launch.TestPath) > 0 ||
		launch.InheritShellEnv != nil && *launch.InheritShellEnv {
		WriteProblem(w, core.Error{Kind: core.Invalid, Detail: "local Debug requires a supported local Go program without attach, shell inheritance, or ad hoc SDK overrides"})
		return
	}
	root := strings.TrimRight(body.Target.Root, "/")
	for _, roots := range [][]string{body.Target.AdditionalRoots, body.Target.ProjectFolders, body.ProjectFolders} {
		for _, candidate := range roots {
			if strings.TrimRight(candidate, "/") != root {
				WriteProblem(w, core.Error{Kind: core.Invalid, Detail: "local Delve currently supports one project root"})
				return
			}
		}
	}
	request := localDebugStart{
		Root: body.Target.Root, Program: launch.Program, CWD: launch.CWD, ConfigID: body.ConfigID, SDKPath: launch.SDKPath,
		Args: launch.Args, Env: launch.Env, Breakpoints: body.Breakpoints,
	}
	snapshot, err := h.controller.Start(r.Context(), actor, request)
	writeLocalDebugSnapshot(w, r, snapshot, err)
}

func (h localDebugHTTP) command(w http.ResponseWriter, r *http.Request, actor auth.Context, id string) {
	var body struct {
		Action   string `json:"action"`
		ThreadID *int64 `json:"thread_id"`
		FrameID  *int64 `json:"frame_id"`
	}
	if err := readLocalDebugBody(w, r, &body); err != nil {
		WriteProblem(w, err)
		return
	}
	var snapshot localDebugSnapshot
	var err error
	switch body.Action {
	case "stop":
		snapshot, err = h.controller.Stop(r.Context(), actor, id)
	case "pause":
		snapshot, err = h.controller.Pause(r.Context(), actor, id, body.ThreadID)
	case "continue":
		snapshot, err = h.controller.Continue(r.Context(), actor, id, body.ThreadID)
	case "step_over":
		snapshot, err = h.controller.StepOver(r.Context(), actor, id, body.ThreadID)
	case "step_into":
		snapshot, err = h.controller.StepInto(r.Context(), actor, id, body.ThreadID)
	case "step_out":
		snapshot, err = h.controller.StepOut(r.Context(), actor, id, body.ThreadID)
	case "select_frame":
		snapshot, err = h.controller.SelectFrame(r.Context(), actor, id, body.ThreadID, body.FrameID)
	default:
		WriteProblem(w, core.Error{Kind: core.Invalid, Detail: "local Delve supports Stop, Pause, Continue, Step Over, Step Into, Step Out, and frame selection"})
		return
	}
	writeLocalDebugSnapshot(w, r, snapshot, err)
}

func (h localDebugHTTP) breakpoints(w http.ResponseWriter, r *http.Request, actor auth.Context, id string) {
	var body struct {
		Breakpoints       []localDebugBreakpoint `json:"breakpoints"`
		BreakOnExceptions bool                   `json:"break_on_exceptions"`
	}
	if err := readLocalDebugBody(w, r, &body); err != nil {
		WriteProblem(w, err)
		return
	}
	if body.Breakpoints == nil {
		WriteProblem(w, core.Error{Kind: core.Invalid, Detail: "breakpoints array is required"})
		return
	}
	if body.BreakOnExceptions {
		WriteProblem(w, core.Error{Kind: core.Invalid, Detail: "local Delve exception breakpoint changes are unavailable"})
		return
	}
	snapshot, err := h.controller.ReplaceBreakpoints(r.Context(), actor, id, body.Breakpoints)
	writeLocalDebugSnapshot(w, r, snapshot, err)
}

func (h localDebugHTTP) variables(w http.ResponseWriter, r *http.Request, actor auth.Context, id string) {
	var body struct {
		Reference int64 `json:"variables_reference"`
	}
	if err := readLocalDebugBody(w, r, &body); err != nil {
		WriteProblem(w, err)
		return
	}
	variables, err := h.controller.Variables(r.Context(), actor, id, body.Reference)
	if err != nil {
		WriteProblem(w, err)
		return
	}
	writeJSON(w, r, http.StatusOK, struct {
		Variables []idedap.Variable `json:"variables"`
	}{variables})
}

func (h localDebugHTTP) events(w http.ResponseWriter, r *http.Request, actor auth.Context, id string) {
	snapshot, err := h.controller.Snapshot(actor, id)
	if err != nil {
		WriteProblem(w, err)
		return
	}
	flush := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	for {
		payload, err := json.Marshal(snapshot)
		if err != nil {
			return
		}
		if err := flush.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil && !errors.Is(err, http.ErrNotSupported) {
			return
		}
		if _, err := w.Write(append(append([]byte("data: "), payload...), '\n', '\n')); err != nil {
			return
		}
		if err := flush.Flush(); err != nil {
			return
		}
		_ = flush.SetWriteDeadline(time.Time{})
		snapshot, err = h.controller.NextSnapshot(r.Context(), actor, id, snapshot.Revision)
		if err != nil {
			return
		}
	}
}

func readLocalDebugBody(w http.ResponseWriter, r *http.Request, body any) error {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	if err := decoder.Decode(body); err != nil || !errors.Is(decoder.Decode(new(any)), io.EOF) {
		return core.Error{Kind: core.Invalid, Detail: "invalid debugger request"}
	}
	return nil
}

func writeLocalDebugSnapshot(w http.ResponseWriter, r *http.Request, snapshot localDebugSnapshot, err error) {
	if err != nil {
		WriteProblem(w, err)
		return
	}
	writeJSON(w, r, http.StatusOK, struct {
		Session localDebugSnapshot `json:"session"`
	}{snapshot})
}
