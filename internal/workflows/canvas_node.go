package workflows

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"otto/internal/orderedjson"
	"otto/internal/settings"
	"otto/internal/textutil"
	"path/filepath"
	"strings"
)

// Source canvas accepts an empty matched fence and, when the requested language
// is absent, returns text after the first bare fence (including its language).
// agentrun.ExtractFenced deliberately has different nonempty/exact-lang rules.
func ExtractCanvasCodeBlock(text, lang string) (string, bool) {
	fence := "```" + lang
	start := strings.Index(text, fence)
	if start >= 0 {
		start += len(fence)
	} else {
		start = strings.Index(text, "```")
		if start < 0 {
			return "", false
		}
		start += 3
	}
	rest := text[start:]
	end := strings.Index(rest, "```")
	if end < 0 {
		return "", false
	}
	return strings.TrimSpace(rest[:end]), true
}
func CanvasNodeExt(mode string) string {
	switch mode {
	case "excalidraw":
		return "json"
	case "d2":
		return "d2"
	}
	return "mmd"
}
func CanvasRel(runID, nodeID, extension string) string {
	name := nodeID
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") || strings.HasPrefix(name, ".") {
		name = Slug(nodeID)
	}
	return "workflow-canvas/" + runID + "/" + name + "." + extension
}
func BuildCanvasTurn(in AgentTurnInput) (AgentTurnSpec, string, error) {
	p := bindingFields(in.Node.Params)
	prompt, ok := stringSpec(p, "prompt")
	if !ok {
		prompt = "Create a clear diagram of the system/flow described in the input."
	}
	mode, ok := stringSpec(p, "mode")
	if !ok {
		mode = "mermaid"
	}
	provider, ok := stringSpec(p, "provider")
	if !ok || strings.TrimSpace(provider) == "" {
		provider = in.DefaultProvider
	}
	value, e := orderedjson.Decode(cloneRaw(in.Input))
	if e != nil {
		return AgentTurnSpec{}, mode, invalid(e.Error())
	}
	compact, e := orderedjson.Marshal(value)
	if e != nil {
		return AgentTurnSpec{}, mode, invalid(e.Error())
	}
	full := fmt.Sprintf("Produce a %s diagram. %s\nReply with ONLY a ```%s code block.\n\n[context]\n%s", mode, prompt, mode, textutil.ClipBytes(string(compact), 4000))
	spec := BuildNodeAgentTurn(NodeAgentTurnInput{WorkflowName: in.WorkflowName, RunID: in.RunID, Provider: provider, Prompt: full, CWD: NodeCWD(in.Node, in.Input, in.RunCWD, in.Home), Node: in.Node, StuckAfter: in.StuckAfter})
	return spec, mode, nil
}

type canvasArtifact struct {
	SceneID   string `json:"scene_id"`
	Path      string `json:"path"`
	Mode      string `json:"mode"`
	Diagram   string `json:"diagram"`
	Written   bool   `json:"written"`
	SessionID string `json:"session_id"`
}

func writeCanvasArtifact(dataDir, runID, nodeID, mode, diagram string) canvasArtifact {
	relative := CanvasRel(runID, nodeID, CanvasNodeExt(mode))
	path := filepath.Join(dataDir, filepath.FromSlash(relative))
	_ = os.MkdirAll(filepath.Dir(path), 0700)
	written := os.WriteFile(path, []byte(diagram), 0600) == nil
	return canvasArtifact{SceneID: relative, Path: path, Mode: mode, Diagram: diagram, Written: written}
}
func (s *Service) executeCanvas(ctx context.Context, runID string, node Node, input json.RawMessage) (json.RawMessage, []string, error) {
	if s.o.Agents == nil {
		return nil, nil, invalid("unsupported workflow node kind in pure driver: canvas (actual managed agent host unavailable)")
	}
	r, e := s.o.Store.GetRun(ctx, runID)
	if e != nil {
		return nil, nil, e
	}
	wf, e := s.o.Store.DefinitionForRun(ctx, r)
	if e != nil {
		return nil, nil, e
	}
	ws, e := s.o.Workspaces.Get(ctx, r.WorkspaceID)
	if e != nil {
		return nil, nil, e
	}
	runCWD := ws.RootPath
	if cwd, ok := stringSpec(bindingFields(s.runInput(runID, wf, r)), "working_directory"); ok && strings.TrimSpace(cwd) != "" {
		runCWD = expandAgentTilde(cwd, s.o.Agents.Home)
	}
	stall, _ := settings.New(s.o.Store.db).Get(ctx, "wf_step_stall_secs")
	spec, mode, e := BuildCanvasTurn(AgentTurnInput{WorkflowName: wf.Name, RunID: runID, Node: node, Input: input, RunCWD: runCWD, Home: s.o.Agents.Home, DefaultProvider: s.nodeDefaultProvider(ctx, runID, ws), StuckAfter: AgentStallDuration(stall)})
	if e != nil {
		return nil, nil, e
	}
	result, logs, e := s.runNodeAgent(ctx, r, wf, ws, node, spec)
	if e != nil {
		return nil, logs, e
	}
	diagram, ok := ExtractCanvasCodeBlock(result.Reply, mode)
	if !ok {
		diagram = result.Reply
	}
	artifact := writeCanvasArtifact(s.o.DataDir, runID, node.ID, mode, diagram)
	artifact.SessionID = result.SessionID
	logs = append(logs, fmt.Sprintf("canvas: %s diagram (%d bytes)", mode, len(diagram)))
	if agentStopWanted(node) {
		logs = append(logs, s.stopAgentSession(context.WithoutCancel(ctx), result.SessionID, runID)...)
	}
	return encodeRaw(artifact), logs, nil
}
