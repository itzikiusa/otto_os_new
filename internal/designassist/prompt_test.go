package designassist

import (
	"bytes"
	"encoding/json"
	"fmt"
	"otto/internal/designhall"
	"strings"
	"testing"
)

func offeredFixture(n int) []designhall.OfferedRef {
	out := []designhall.OfferedRef{}
	for i := 1; i <= n; i++ {
		v := fmt.Sprint("V", i)
		seq := int64(i + 2)
		out = append(out, designhall.OfferedRef{Label: fmt.Sprint("R", i), ArtifactID: fmt.Sprint("A", i), VersionID: &v, Seq: &seq, Title: fmt.Sprint("Ref ", i), Studio: "site", Format: "html", Status: "shipped", Source: "search"})
	}
	return out
}
func TestSourceBriefDeterministicBoundedNumbered(t *testing.T) {
	refs := offeredFixture(2)
	head := int64(4)
	brand := `"Brand" v2: color.primary #123`
	b := BriefInput{ArtifactID: "ART", Title: "Launch hero", Studio: "site", Format: "html", Status: "draft", HeadSeq: &head, Mode: Refine, Story: &StoryBrief{Label: "LOY-142 Rewards+", Excerpt: "AC: join in one tap"}, Uses: []string{`embeds → "Card" (3d, scene3d) otto://design/C`}, Brand: &brand, References: []BriefReference{{refs[0], true}, {refs[1], true}}, Rules: [][2]string{{"variant_direction:bold", "Lead bold."}}, Memories: []string{"Heroes: keep the CTA above the fold"}, Selection: json.RawMessage(`{"node_id":"hero"}`), HasRender: true}
	s := RenderBrief(b)
	if s != RenderBrief(b) {
		t.Fatal("non-deterministic")
	}
	for _, v := range []string{"[R1] Ref 1 (site, shipped, v3) — otto://design/A1@v3", "thumbnail refs/R2.png", "LOY-142 Rewards+", "AC: join in one tap", "- [variant_direction:bold] Lead bold.", "render/current.png"} {
		if !strings.Contains(s, v) {
			t.Fatal(v, s)
		}
	}
	b.Story = &StoryBrief{Label: "S", Excerpt: strings.Repeat("x", 40000)}
	for i := 0; i < 500; i++ {
		b.Uses = append(b.Uses, fmt.Sprintf("link %d %s", i, strings.Repeat("y", 100)))
	}
	if n := len(RenderBrief(b)); n > MaxBriefBytes {
		t.Fatal(n)
	}
}
func TestSourcePromptSentinelFileRefsRulesDirection(t *testing.T) {
	a, e := AdapterFor("html", nil)
	if e != nil {
		t.Fatal(e)
	}
	p := BuildPrompt(PromptInput{UserPrompt: "bolder hero", Mode: Variant, Title: "Landing", Studio: "site", Adapter: a, Direction: &VariantDirection{Label: "explore", Text: "Try something bold.", K: 2, N: 3}, References: offeredFixture(1), Rules: [][2]string{{"a11y:contrast", "Check contrast."}}, Selection: json.RawMessage(`{"section_id":"hero"}`)})
	if !strings.HasPrefix(p, "OTTO_TASK: design_assist") {
		t.Fatal(p)
	}
	for _, v := range []string{"`design.html`", "[R1] Ref 1", "Applied your team rules", `variant 2 of 3, "explore"`, `"section_id":"hero"`, "Request: bolder hero"} {
		if !strings.Contains(p, v) {
			t.Fatal(v, p)
		}
	}
	c := BuildPrompt(PromptInput{UserPrompt: "review", Mode: Critique, Title: "T", Studio: "frames", Adapter: a})
	if !strings.Contains(c, "MODE: critique") || !strings.Contains(c, "do NOT modify") || !strings.Contains(c, "do not cite any") || strings.Contains(c, "TEAM RULES") {
		t.Fatal(c)
	}
}
func TestSourceProvenanceOfferedCitedBounded(t *testing.T) {
	refs := offeredFixture(3)
	cit := designhall.VerifyCitations(refs, "hero rhythm from [R2] and grid from [R9]", nil)
	sid := "S1"
	p := BuildProvenance(ProvenanceInput{TurnID: "T1", Mode: Refine, Branch: "main", Provider: "claude", SessionID: &sid, UserPrompt: "make it bolder", References: refs, Citations: cit, Brand: json.RawMessage(`{"artifact_id":"B","version_id":"BV","seq":2}`), RuleKeys: []string{"variant_direction:bold"}, Selection: json.RawMessage(`{"node_id":"hero"}`)})
	var v map[string]any
	if e := json.Unmarshal(p, &v); e != nil {
		t.Fatal(e)
	}
	if a := v["assist"].(map[string]any); a["turn_id"] != "T1" || a["branch"] != "main" {
		t.Fatal(v)
	}
	if len(v["references_offered"].([]any)) != 3 || v["references_cited"].([]any)[0].(map[string]any)["label"] != "R2" || v["citations_unverified"].([]any)[0] != "R9" || v["brand_kit"].(map[string]any)["seq"] != float64(2) {
		t.Fatal(v)
	}
	if _, ok := v["selection"].(string); !ok {
		t.Fatal(v)
	}
	d := "explore"
	p = BuildProvenance(ProvenanceInput{TurnID: "T2", Mode: Variant, Branch: designhall.VariantBranchName("R", 2), Direction: &d, Provider: "codex", UserPrompt: "x"})
	if e := json.Unmarshal(p, &v); e != nil {
		t.Fatal(e)
	}
	a := v["assist"].(map[string]any)
	if a["direction"] != "explore" || a["branch"] != "variant/R/2" {
		t.Fatal(v)
	}
	if _, e := designhall.BoundJSON(p, designhall.MaxProvenanceBytes, "p"); e != nil {
		t.Fatal(e)
	}
	p = BuildProvenance(ProvenanceInput{TurnID: "T3", Branch: "main", Brand: json.RawMessage(`{"value":"` + strings.Repeat("b", 20000) + `"}`)})
	if !bytes.Contains(p, []byte(`"truncated":true`)) || len(p) > designhall.MaxProvenanceBytes {
		t.Fatal(string(p))
	}
}
