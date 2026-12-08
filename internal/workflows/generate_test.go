package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

type generationTurn struct {
	reply, prompt, cwd string
	model              *string
	timeout            time.Duration
	err                error
}

func (f *generationTurn) RunAgent(ctx context.Context, prompt, cwd string, model *string, timeout time.Duration) (string, error) {
	f.prompt = prompt
	f.cwd = cwd
	f.model = model
	f.timeout = timeout
	return f.reply, f.err
}
func TestResidualGenerationSourcePromptSanitizeAndLayout(t *testing.T) {
	t.Parallel()
	condition := " result == true "
	reply := Graph{Nodes: []Node{{ID: "trigger", Kind: "manual_trigger", Params: json.RawMessage(`{"drop":"{{input.x}}","keep":"read {{input.x}} please","nested":[" {{value}} ",{"drop":"{{x}}","n":9007199254740993}]}`)}, {ID: "agent", Kind: "agent_prompt", Params: json.RawMessage(`{}`)}, {ID: "drop", Kind: "made_up", Params: json.RawMessage(`null`)}}, Edges: []Edge{{ID: "ok", Source: "trigger", Target: "agent", Condition: &condition}, {ID: "dangling", Source: "agent", Target: "drop"}}}
	raw, _ := json.Marshal(reply)
	fake := &generationTurn{reply: "```json\n" + string(raw) + "\n```"}
	graph := GenerateGraph(context.Background(), fake, "/captured/workspace", "ship safely")
	if fake.cwd != "/captured/workspace" || fake.model != nil || fake.timeout != 120*time.Second || !strings.HasSuffix(fake.prompt, "Goal: ship safely") || !strings.Contains(fake.prompt, "There is NO template interpolation") || !strings.Contains(fake.prompt, "{{input.x}}") {
		t.Fatalf("wrong source agent call %+v", fake)
	}
	if len(graph.Nodes) != 2 || len(graph.Edges) != 1 || *graph.Edges[0].Condition != "output.result == true" || graph.Nodes[0].X != 40 || graph.Nodes[1].X != 320 || graph.Nodes[1].Y != 40 {
		t.Fatalf("source graph %+v", graph)
	}
	params := string(graph.Nodes[0].Params)
	if strings.Contains(params, `"drop"`) || !strings.Contains(params, "9007199254740993") || !strings.Contains(params, "read {{input.x}} please") {
		t.Fatal(params)
	}
}
func TestResidualGenerationSourceFallbackAndUnknownOnlyBehavior(t *testing.T) {
	t.Parallel()
	for _, fake := range []*generationTurn{{reply: "junk"}, {reply: `{"nodes":[],"edges":[]}`}, {err: errors.New("unavailable")}} {
		graph := GenerateGraph(context.Background(), fake, "/private", "literal {{goal}}")
		if len(graph.Nodes) != 2 || len(graph.Edges) != 1 || graph.Nodes[1].X != 320 || string(graph.Nodes[1].Params) != `{"prompt":"literal {{goal}}"}` {
			t.Fatal(graph)
		}
	}
	graph := GenerateGraph(context.Background(), &generationTurn{reply: `{"nodes":[{"id":"x","kind":"unknown"}],"edges":[]}`}, "/private", "goal")
	if len(graph.Nodes) != 0 || len(graph.Edges) != 0 {
		t.Fatal("source sanitizes after nonempty admission, without a second fallback", graph)
	}
}
func TestResidualGenerationSourceTitleAndBraceScanner(t *testing.T) {
	t.Parallel()
	if GeneratedTitle("one two three four five six seven") != "one two three four five six" {
		t.Fatal("six words")
	}
	long := strings.Repeat("界", 32)
	if GeneratedTitle(long) != strings.Repeat("界", 31)+"…" {
		t.Fatal(GeneratedTitle(long))
	}
	if _, ok := extractGeneratedGraph(`prose {"nodes":[{"id":"x","kind":"agent_prompt","params":{"prompt":"}"}}],"edges":[]} suffix`); ok {
		t.Fatal("source fallback brace scanner must not be silently strengthened")
	}
}
