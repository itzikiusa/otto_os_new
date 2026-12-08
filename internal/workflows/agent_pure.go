package workflows

import (
	"encoding/json"
	"math"
	"otto/internal/agentrun"
	"otto/internal/orderedjson"
	"otto/internal/skillinline"
	"otto/internal/textutil"
	"strings"
	"time"
)

const WorkflowStepRules = `

[workflow step — completion protocol]
You are one automated workflow step. You MAY delegate to sub-agents or background tasks.
- The step is finished only when EVERY sub-agent / background task you launched has reported back and you have folded its result into your work.
- Write your handoff file LAST — after all results are in. Never write it while anything you launched is still running.
- Do not end with "waiting for …": if you are waiting, keep waiting (the harness will wake you when a task finishes).
- Stop every background process you started (dev servers, watchers) before you finish.
`

func NodeSkillNames(params json.RawMessage) []string {
	p := bindingFields(params)
	out := []string{}
	seen := map[string]bool{}
	push := func(name string) {
		name = strings.TrimSpace(name)
		if name != "" && !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	if name, ok := stringSpec(p, "skill"); ok {
		push(name)
	}
	for _, key := range []string{"skills", "lenses"} {
		var values []json.RawMessage
		if json.Unmarshal(p[key], &values) == nil {
			for _, v := range values {
				var text string
				if json.Unmarshal(v, &text) == nil {
					push(text)
				}
			}
		}
	}
	return out
}
func expandAgentTilde(path, home string) string {
	if home == "" {
		return path
	}
	if path == "~" {
		return home
	}
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		return strings.TrimRight(home, "/") + "/" + rest
	}
	return path
}
func NodeCWD(node Node, input json.RawMessage, runCWD, home string) string {
	p := bindingFields(node.Params)
	raw, present := p["cwd"]
	if !present {
		raw = p["working_directory"]
	}
	selected, ok := stringSpec(map[string]json.RawMessage{"value": raw}, "value")
	if !ok {
		selected, _ = stringSpec(bindingFields(input), "working_directory")
	}
	if strings.TrimSpace(selected) == "" {
		return runCWD
	}
	return expandAgentTilde(selected, home)
}
func AgentStallDuration(raw json.RawMessage) time.Duration {
	secs := unsignedParam(encodeRaw(map[string]json.RawMessage{"value": raw}), "value", 300)
	if secs == 0 {
		return agentrun.StuckIdle
	}
	// Rust Duration admits u64 seconds. This internal Go representation saturates
	// only beyond MaxDuration; the real turn/run still has its source10h backstop.
	if secs > uint64(math.MaxInt64/int64(time.Second)) {
		return time.Duration(math.MaxInt64)
	}
	return time.Duration(secs) * time.Second
}

type AgentTurnInput struct {
	WorkflowName, RunID           string
	Node                          Node
	Input                         json.RawMessage
	RunCWD, Home, DefaultProvider string
	Files                         *RunContextFiles
	Step                          int
	Iteration                     *uint64
	InnerIndex                    *int
	StuckAfter                    time.Duration
	Skills                        *skillinline.Resolver
}
type AgentTurnSpec struct {
	Request agentrun.TurnRequest
	Options agentrun.TurnOptions
}

// BuildAgentTurn assembles source data for the actual managed turn service. It
// neither starts a session nor fabricates a reply/association/completion signal.
func BuildAgentTurn(in AgentTurnInput) (AgentTurnSpec, error) {
	p := bindingFields(in.Node.Params)
	prompt, _ := stringSpec(p, "prompt")
	if in.Node.Kind == "prepare_context" {
		prompt = strings.TrimSpace(prompt)
	}
	if strings.TrimSpace(prompt) == "" {
		return AgentTurnSpec{}, invalid("agent node: empty prompt")
	}
	provider, ok := stringSpec(p, "provider")
	if !ok || strings.TrimSpace(provider) == "" {
		provider = in.DefaultProvider
	}
	cwd := NodeCWD(in.Node, in.Input, in.RunCWD, in.Home)
	label := displayName(in.Node)
	preamble := ""
	var done *string
	if in.Files != nil {
		preamble = in.Files.PreambleFor(in.Step, label, in.Iteration, in.InnerIndex)
		done = in.Files.StepMDPath(StepBaseName(in.Step, label, in.Iteration, in.InnerIndex))
	}
	raw := in.Input
	if len(raw) == 0 {
		raw = json.RawMessage(`null`)
	}
	value, e := orderedjson.Decode(raw)
	if e != nil {
		return AgentTurnSpec{}, invalid(e.Error())
	}
	encoded, e := orderedjson.Marshal(value)
	if e != nil {
		return AgentTurnSpec{}, invalid(e.Error())
	}
	full := preamble + prompt + "\n\n[input data]\n" + textutil.ClipBytes(string(encoded), 4000)
	names := NodeSkillNames(in.Node.Params)
	if len(names) > 0 {
		if in.Skills == nil {
			return AgentTurnSpec{}, invalid("workflow skill-inline resolver unavailable")
		}
		var prefix strings.Builder
		for _, name := range names {
			if text := in.Skills.Resolve(name); text != "" {
				prefix.WriteString(text)
				prefix.WriteString("\n\n---\n\n")
			}
		}
		full = prefix.String() + full
	}
	return BuildNodeAgentTurn(NodeAgentTurnInput{WorkflowName: in.WorkflowName, RunID: in.RunID, Provider: provider, Prompt: full, CWD: cwd, Node: in.Node, DoneFile: done, StuckAfter: in.StuckAfter}), nil
}
