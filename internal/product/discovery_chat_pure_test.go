package product

import (
	"strings"
	"testing"
	"unicode/utf8"

	"otto/internal/orderedjson"
	"otto/internal/productrepo"
)

func TestSourceDiscoveryRelinksReplacementSession(t *testing.T) {
	if !discoverySessionLinkChanged(ptr("deleted"), "replacement") {
		t.Fatal("replacement not relinked")
	}
	if !discoverySessionLinkChanged(nil, "first") {
		t.Fatal("first not linked")
	}
	if discoverySessionLinkChanged(ptr("same"), "same") {
		t.Fatal("same relinked")
	}
}
func TestSourceDiscoveryContextIncludesVersionMockupAndReport(t *testing.T) {
	atts := []discoveryContextAttachment{{"flow.mmd", "text/vnd.mermaid", "/data/a/flow.mmd", ptr("sequenceDiagram\n A->>B: x")}}
	s := formatDiscoveryContext("Login", "As a user I log in.", atts, ptr("Affected: auth-svc."), []string{"What is the lockout policy?"}, []string{"saw a similar flow in billing"})
	if !strings.Contains(s, "As a user I log in.") {
		t.Fatal(s)
	}
	if !strings.Contains(s, "flow.mmd") {
		t.Fatal(s)
	}
	if !strings.Contains(s, "A->>B: x") {
		t.Fatal(s)
	}
	if !strings.Contains(s, "Affected: auth-svc") {
		t.Fatal(s)
	}
	if !strings.Contains(s, "lockout policy") {
		t.Fatal(s)
	}
	if !strings.Contains(s, "billing") {
		t.Fatal(s)
	}
}
func TestSourceDiscoveryContextRespectsBudget(t *testing.T) {
	s := formatDiscoveryContext("T", strings.Repeat("x", discoveryContextBudget*2), nil, nil, nil, nil)
	if utf8.RuneCountInString(s) > discoveryContextBudget+32 {
		t.Fatal(len(s))
	}
	if !strings.Contains(s, "[truncated]") {
		t.Fatal(s)
	}
}
func TestSourceDiscoveryPromptHasSentinelAndActionsContract(t *testing.T) {
	p := buildDiscoveryChatPrompt("# Context\nbody", []productrepo.DiscoveryChatMessage{{Role: "user", Body: "hi"}}, "scope X")
	if !strings.Contains(p, "OTTO_TASK: discovery_chat") {
		t.Fatal(p)
	}
	if !strings.Contains(p, "apply_draft") {
		t.Fatal(p)
	}
	if !strings.Contains(p, "create_canvas") {
		t.Fatal(p)
	}
	if !strings.Contains(p, "scope X") {
		t.Fatal(p)
	}
}
func TestSourceDiscoverySplitActionsExtractsArrayAndProse(t *testing.T) {
	md, actions := splitDiscoveryActions("Here's my take.\n\n```json\n{\"actions\":[{\"type\":\"add_questions\",\"questions\":[{\"text\":\"q1\"}]}]}\n```")
	if md != "Here's my take." {
		t.Fatal(md)
	}
	if actions == nil || !strings.Contains(*actions, "add_questions") {
		t.Fatal(actions)
	}
}
func TestSourceDiscoverySplitKeepsExampleFenceAndTrailingProse(t *testing.T) {
	raw := "The webhook body looks like\n\n```json\n{\"event\":\"paid\"}\n```\n\nEdge cases: refunds, retries.\n\n```json\n{\"actions\":[{\"type\":\"add_questions\",\"questions\":[{\"text\":\"q1\"}]}]}\n```\n\nTell me which fits."
	md, actions := splitDiscoveryActions(raw)
	if actions == nil || !strings.Contains(*actions, "add_questions") {
		t.Fatal(actions)
	}
	if !strings.Contains(md, `{"event":"paid"}`) {
		t.Fatal(md)
	}
	if !strings.Contains(md, "Edge cases: refunds, retries.") {
		t.Fatal(md)
	}
	if !strings.Contains(md, "Tell me which fits.") {
		t.Fatal(md)
	}
	if strings.Contains(md, "add_questions") {
		t.Fatal(md)
	}
}
func TestSourceDiscoveryBareObjectKeepsPlaceholdersAndProse(t *testing.T) {
	md, actions := splitDiscoveryActions("Use the `{orderId}` path parameter. {\"actions\":[{\"type\":\"add_questions\",\"questions\":[]}]} And log it.")
	if actions == nil {
		t.Fatal("actions missing")
	}
	if md != "Use the `{orderId}` path parameter.\n\nAnd log it." {
		t.Fatal(md)
	}
}
func TestSourceDiscoveryNoBlockKeepsProse(t *testing.T) {
	raw := "Just some thoughts, no proposal yet."
	md, actions := splitDiscoveryActions(raw)
	if md != raw {
		t.Fatal(md)
	}
	if actions != nil {
		t.Fatal(actions)
	}
}
func discoveryFixtureAction(t *testing.T, raw string) any {
	t.Helper()
	v, e := orderedjson.Decode([]byte(raw))
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func discoveryDocString(t *testing.T, doc *orderedjson.Object, key string) string {
	t.Helper()
	v, ok := doc.Get(key)
	if !ok {
		t.Fatal("missing", key)
	}
	s, ok := v.(string)
	if !ok {
		t.Fatal("not string", key, v)
	}
	return s
}
func TestSourceDiscoveryCanvasMermaidUsesFileBackedShape(t *testing.T) {
	doc := discoveryCanvasDoc(discoveryFixtureAction(t, `{"type":"create_canvas","title":"Seq","mermaid":"sequenceDiagram\n A->>B: x"}`), "Seq")
	if discoveryDocString(t, doc, "type") != "otto-canvas" {
		t.Fatal(doc)
	}
	if discoveryDocString(t, doc, "format") != "mermaid" {
		t.Fatal(doc)
	}
	if !strings.Contains(discoveryDocString(t, doc, "source"), "A->>B") {
		t.Fatal(doc)
	}
}
func TestSourceDiscoveryCanvasNodesSynthesizeMermaid(t *testing.T) {
	doc := discoveryCanvasDoc(discoveryFixtureAction(t, `{"type":"create_canvas","nodes":[{"id":"a","label":"Start"},{"id":"b-2","label":"End \"quoted\""}],"edges":[{"from":"a","to":"b-2"}]}`), "Flow")
	if discoveryDocString(t, doc, "format") != "mermaid" {
		t.Fatal(doc)
	}
	src := discoveryDocString(t, doc, "source")
	if !strings.HasPrefix(src, "flowchart TD") {
		t.Fatal(src)
	}
	if !strings.Contains(src, `a["Start"]`) {
		t.Fatal(src)
	}
	if !strings.Contains(src, `b_2["End 'quoted'"]`) {
		t.Fatal(src)
	}
	if !strings.Contains(src, "a --> b_2") {
		t.Fatal(src)
	}
}
