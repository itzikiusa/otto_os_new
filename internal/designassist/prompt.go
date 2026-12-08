package designassist

import (
	"encoding/json"
	"fmt"
	"otto/internal/designhall"
	"otto/internal/orderedjson"
	"otto/internal/skills"
	"otto/internal/textutil"
	"strings"
)

const MaxPromptChars = 8000
const MaxRulesInBrief = 20
const MaxMemories = 6
const MaxLinkLines = 12

type StoryBrief struct{ Label, Excerpt string }
type BriefReference struct {
	Reference designhall.OfferedRef
	PNG       bool
}
type BriefInput struct {
	ArtifactID, Title, Studio, Format, Status string
	HeadSeq                                   *int64
	Mode                                      Mode
	Story                                     *StoryBrief
	Uses, UsedIn                              []string
	Brand                                     *string
	References                                []BriefReference
	Rules                                     [][2]string
	Memories                                  []string
	Selection                                 json.RawMessage
	HasRender                                 bool
}

func RefLine(o designhall.OfferedRef) string {
	v, uri := "", designhall.DesignURIPrefix+o.ArtifactID
	if o.Seq != nil {
		v = fmt.Sprintf(", v%d", *o.Seq)
		uri += fmt.Sprintf("@v%d", *o.Seq)
	}
	return fmt.Sprintf("[%s] %s (%s, %s%s) — %s", o.Label, textutil.ClipChars(o.Title, 120), o.Studio, o.Status, v, uri)
}
func RenderBrief(b BriefInput) string {
	var s strings.Builder
	fmt.Fprintf(&s, "# Design context — %s\n\n", textutil.ClipChars(b.Title, 200))
	head := ""
	if b.HeadSeq != nil {
		head = fmt.Sprintf(" · v%d", *b.HeadSeq)
	}
	fmt.Fprintf(&s, "Artifact: `otto://design/%s` · studio %s · format %s · status %s%s\nMode: %s\n\n", b.ArtifactID, b.Studio, b.Format, b.Status, head, b.Mode)
	s.WriteString("## Story\n")
	if b.Story != nil {
		fmt.Fprintf(&s, "%s\n\n%s\n\n", textutil.ClipChars(b.Story.Label, 200), strings.TrimSpace(b.Story.Excerpt))
	} else {
		s.WriteString("(no linked story)\n\n")
	}
	s.WriteString("## Links\n")
	if len(b.Uses) == 0 && len(b.UsedIn) == 0 {
		s.WriteString("(none)\n")
	}
	for _, l := range first(b.Uses, MaxLinkLines) {
		fmt.Fprintf(&s, "- uses: %s\n", l)
	}
	for _, l := range first(b.UsedIn, MaxLinkLines) {
		fmt.Fprintf(&s, "- used in: %s\n", l)
	}
	s.WriteString("\n## Brand kit\n")
	if b.Brand != nil {
		fmt.Fprintf(&s, "%s\n\n", strings.TrimSpace(*b.Brand))
	} else {
		s.WriteString("(no brand kit linked — keep to a small, consistent palette)\n\n")
	}
	s.WriteString("## References (cite what you borrow as [R1] …)\n")
	if len(b.References) == 0 {
		s.WriteString("(none offered — do not cite any)\n")
	}
	for _, r := range b.References {
		extra := ""
		if r.PNG {
			extra = ", thumbnail refs/" + r.Reference.Label + ".png"
		}
		fmt.Fprintf(&s, "%s — excerpt refs/%s.json%s\n", RefLine(r.Reference), r.Reference.Label, extra)
	}
	s.WriteString("\n## Team rules (approved by a person)\n")
	if len(b.Rules) == 0 {
		s.WriteString("(none yet)\n")
	}
	for _, r := range first(b.Rules, MaxRulesInBrief) {
		fmt.Fprintf(&s, "- [%s] %s\n", r[0], textutil.ClipChars(r[1], 400))
	}
	s.WriteString("\n## Team memory (design)\n")
	if len(b.Memories) == 0 {
		s.WriteString("(none)\n")
	}
	for _, m := range first(b.Memories, MaxMemories) {
		fmt.Fprintf(&s, "- %s\n", textutil.ClipChars(m, 300))
	}
	s.WriteByte('\n')
	if b.Selection != nil {
		s.WriteString("## Selection (focus the change here)\n```json\n")
		s.WriteString(textutil.ClipChars(valueString(b.Selection), MaxSelectionBytes))
		s.WriteString("\n```\n\n")
	}
	if b.HasRender {
		s.WriteString("The current render is `render/current.png`.\n")
	}
	return capBytes(s.String(), MaxBriefBytes)
}
func first[T any](v []T, n int) []T {
	if len(v) > n {
		return v[:n]
	}
	return v
}
func valueString(raw []byte) string {
	v, e := orderedjson.Decode(raw)
	if e != nil {
		return "null"
	}
	b, e := orderedjson.Marshal(v)
	if e != nil {
		return "null"
	}
	return string(b)
}
func value(raw []byte) any { v, _ := orderedjson.Decode(raw); return v }

type VariantDirection struct {
	Label, Text string
	K, N        uint64
}
type PromptInput struct {
	UserPrompt    string
	Mode          Mode
	Title, Studio string
	Adapter       Adapter
	Direction     *VariantDirection
	References    []designhall.OfferedRef
	Rules         [][2]string
	Selection     json.RawMessage
}

func BuildPrompt(p PromptInput) string {
	var s strings.Builder
	fmt.Fprintf(&s, "OTTO_TASK: design_assist\nYou are Otto's design agent in Design Hall, working on \"%s\" (%s studio). You are EDITING the file `%s` in your working directory. Read it, make the change IN PLACE and save it; it must always hold %s (no ``` fences inside the file).\n\n%s\n\nFORMAT RULES:\n%s\nCONTEXT: read `CONTEXT.md` first — the story and its acceptance criteria, the links, the brand kit, the numbered references and the team's approved design rules. Reference excerpts are in `refs/` (R1.json …, with R1.png thumbnails when available); `render/current.png` is the current render when present.\n", textutil.ClipChars(p.Title, 200), p.Studio, p.Adapter.AgentFile, p.Adapter.Kind, p.Mode.Instructions(), FormatRules(p.Adapter))
	if d := p.Direction; d != nil {
		fmt.Fprintf(&s, "\nDIRECTION (variant %d of %d, \"%s\"): %s\n", d.K, d.N, d.Label, d.Text)
	}
	s.WriteString("\nREFERENCES you may build on:\n")
	if len(p.References) == 0 {
		s.WriteString("(none offered — do not cite any)\n")
	}
	for _, r := range p.References {
		s.WriteString(RefLine(r) + "\n")
	}
	s.WriteString("CITATIONS: when you borrow from a reference, name it inline in your summary by its label in brackets (e.g. \"layout rhythm from [R2]\"). Optionally also write `provenance.json` as {\"refs\":[\"R1\"],\"why\":\"<one line>\"}. Never cite a reference that is not listed above — unlisted citations are discarded.\n")
	if len(p.Rules) > 0 {
		s.WriteString("\nTEAM RULES (approved by a person — apply them unless the request says otherwise; when you do, start your summary with \"Applied your team rules: …\"):\n")
		for _, r := range first(p.Rules, MaxRulesInBrief) {
			fmt.Fprintf(&s, "- [%s] %s\n", r[0], textutil.ClipChars(r[1], 400))
		}
	}
	if p.Selection != nil {
		fmt.Fprintf(&s, "\nFOCUS: the user selected %s — change that part and leave the rest intact.\n", textutil.ClipChars(valueString(p.Selection), 1000))
	}
	if name := SkillFor(p.Adapter); name != "" {
		if body, ok := skills.BundledBody(name); ok && strings.TrimSpace(body) != "" {
			fmt.Fprintf(&s, "\nSKILL `%s` — follow it:\n%s\n", name, strings.TrimSpace(body))
		}
	}
	fmt.Fprintf(&s, "\nReply with ONE short sentence describing what you changed (with its [R…] citations).\n\nRequest: %s\n", textutil.ClipChars(p.UserPrompt, MaxPromptChars))
	return s.String()
}
func SkillFor(a Adapter) string {
	switch a.Format {
	case "scene3d":
		return "otto-design-3d"
	case "html", "svg", "excalidraw", "otto-site", "otto-layout", "otto-brand":
		return "otto-design-2d"
	}
	return ""
}

type ProvenanceInput struct {
	TurnID     string
	Mode       Mode
	Branch     string
	Direction  *string
	Provider   string
	SessionID  *string
	UserPrompt string
	References []designhall.OfferedRef
	Citations  designhall.CitationReport
	Brand      json.RawMessage
	RuleKeys   []string
	Selection  json.RawMessage
}

func fields(kv ...any) *orderedjson.Object {
	o := orderedjson.New()
	for i := 0; i+1 < len(kv); i += 2 {
		o.Set(kv[i].(string), kv[i+1])
	}
	return o
}
func BuildProvenance(p ProvenanceInput) json.RawMessage {
	assist := fields("turn_id", p.TurnID, "mode", p.Mode, "branch", p.Branch, "direction", p.Direction, "provider", p.Provider, "session_id", p.SessionID)
	refs := []any{}
	for _, r := range p.References {
		refs = append(refs, fields("label", r.Label, "artifact_id", r.ArtifactID, "version_id", r.VersionID, "seq", r.Seq, "title", textutil.ClipChars(r.Title, 120), "source", r.Source))
	}
	cited := first(p.Citations.Cited, 16)
	if cited == nil {
		cited = []designhall.CitedRef{}
	}
	unknown := first(p.Citations.Unverified, 16)
	if unknown == nil {
		unknown = []string{}
	}
	rules := first(p.RuleKeys, MaxRulesInBrief)
	if rules == nil {
		rules = []string{}
	}
	var sel *string
	if p.Selection != nil {
		s := textutil.ClipChars(valueString(p.Selection), 1000)
		sel = &s
	}
	full := fields("assist", assist, "prompt_summary", textutil.ClipChars(strings.TrimSpace(p.UserPrompt), 280), "references_offered", refs, "references_cited", cited, "citations_unverified", unknown, "why", p.Citations.Why, "brand_kit", value(p.Brand), "team_rules", rules, "selection", sel)
	raw, e := orderedjson.Marshal(full)
	if e == nil {
		if bounded, e := designhall.BoundJSON(raw, designhall.MaxProvenanceBytes, "provenance"); e == nil {
			return bounded
		}
	}
	minimal := []any{}
	for _, c := range first(p.Citations.Cited, 8) {
		minimal = append(minimal, fields("label", c.Label, "artifact_id", c.ArtifactID, "seq", c.Seq))
	}
	raw, _ = orderedjson.Marshal(fields("assist", assist, "references_cited", minimal, "truncated", true))
	return raw
}

func FormatRules(a Adapter) string {
	key := a.Format
	if a.CanvasInner != nil {
		key = *a.CanvasInner
	}
	switch key {
	case "html":
		return "- A full `<!doctype html>` page with `<meta name=viewport>`; ALL CSS inline in one `<style>`; NO external requests (no CDNs, fonts, images or scripts — system-ui fonts, CSS shapes, inline SVG).\n- It renders in a sandboxed iframe with scripts disabled — make it look right with pure HTML + CSS.\n- Realistic content from the story (never lorem ipsum); a clear hierarchy and a small cohesive palette.\n"
	case "svg":
		return "- One `<svg xmlns=…>` root, no scripts, no external references.\n"
	case "mermaid":
		return "- Pick the best diagram type (flowchart, sequenceDiagram, classDiagram, erDiagram, stateDiagram-v2); short labels; colour via classDef at the end.\n"
	case "d2":
		return "- Valid D2 only; short labels; group related nodes in containers.\n"
	case "excalidraw":
		return "- `{\"type\":\"excalidraw\",\"version\":2,\"elements\":[…],\"appState\":{…},\"files\":{}}`; `frame` elements as artboards; 8-pt grid; every element a unique `id`, `versionNonce`, `seed`; no images.\n"
	case "scene3d":
		return "- `type: \"otto-scene3d\", version: 1`; metres, y-up, rotation in DEGREES; objects box|sphere|cylinder|cone|torus|plane|text|gltf|group; `gltf` objects reference an existing attachment by `attachment_id` only; unique path-safe ids; ≤ 2000 objects; finite numbers.\n"
	default:
		return "- Keep the document's `type`/`version`; reference other artifacts only as `otto://design/<id>[@v<n>]`.\n"
	}
}
