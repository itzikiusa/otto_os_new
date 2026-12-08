package review

import (
	"fmt"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"os"
	"otto/internal/contextengine"
	"otto/internal/orderedjson"
	"otto/internal/skills"
	"otto/internal/transcript"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

func SlugSkillName(name string) string    { return slug(name, 0) }
func SanitizeLensSlug(name string) string { return slug(name, 40) }
func slug(name string, cap int) string {
	var b strings.Builder
	dash := false
	for _, c := range trim(name) {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' {
			if c >= 'A' && c <= 'Z' {
				c += 32
			}
			b.WriteRune(c)
			dash = false
		} else if b.Len() > 0 && !dash {
			b.WriteByte('-')
			dash = true
		}
		if cap > 0 && b.Len() >= cap {
			break
		}
	}
	return strings.TrimRight(b.String(), "-")
}
func EffectiveProviders(a AgentConfig) []string {
	if len(a.Providers) > 0 {
		return append([]string{}, a.Providers...)
	}
	return []string{a.Provider}
}
func LensOf(a AgentConfig) string {
	if trim(a.Skill) != "" {
		return a.Skill
	}
	return SlugSkillName(a.Name)
}

// Home is captured by the host; this function never discovers a real user profile.
// Ordinary source read-to-string semantics, including symlinks, are intentional.
func ResolveSkillInline(lib *contextengine.Library, name, home string) string {
	var capturedHome *string
	if home != "" {
		capturedHome = &home
	}
	return ResolveSkillInlineWithHome(lib, name, capturedHome)
}

// ResolveSkillInlineWithHome retains the source HOME presence distinction:
// present-empty reads relative .claude/skills, while nil skips that tier. It
// never reads the process environment; the owner captures HOME explicitly.
func ResolveSkillInlineWithHome(lib *contextengine.Library, name string, capturedHome *string) string {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") {
		return ""
	}
	if lib != nil {
		if skill := lib.GetSkill(name); skill != nil {
			out := skill.Body
			if md, ok := lib.SkillPath(name); ok {
				out = AppendSkillReferences(out, md)
			}
			return out
		}
	}
	if body, ok := skills.ProductBody(name); ok {
		return body
	}
	if body, ok := skills.BundledBody(name); ok {
		return body
	}
	if capturedHome != nil && !strings.Contains(name, "..") {
		if b, e := os.ReadFile(transcript.JoinPath(*capturedHome, ".claude", "skills", name, "SKILL.md")); e == nil && utf8.Valid(b) {
			return string(b)
		}
	}
	return ""
}
func AppendSkillReferences(out, skillMD string) string {
	parent := transcript.ParentPath(skillMD)
	if parent == nil {
		return out
	}
	dir := transcript.JoinPath(*parent, "references")
	es, e := os.ReadDir(dir)
	if e != nil {
		return out
	}
	var paths []string
	for _, v := range es {
		if filepath.Ext(v.Name()) == ".md" {
			paths = append(paths, transcript.JoinPath(dir, v.Name()))
		}
	}
	sort.Strings(paths)
	for _, p := range paths {
		if b, e := os.ReadFile(p); e == nil && utf8.Valid(b) {
			out += "\n\n---\n\n# Reference: " + filepath.Base(p) + "\n\n" + string(b)
		}
	}
	return out
}
func ComposeReviewLensPrompt(lens, skill, agentPrompt string) string {
	if trim(skill) == "" {
		return agentPrompt
	}
	lens = trim(lens)
	d := anonymousLensDirective
	if lens != "" {
		d = strings.ReplaceAll(namedLensDirective, "{lens}", lens)
	}
	return d + "\n\n" + skill + "\n\n---\n\n" + agentPrompt
}
func ExpandAgentRuns(cfg Config, mode Mode, lib *contextengine.Library, home string) []AgentRun {
	runs := []AgentRun{}
	if mode != Orchestrator {
		for _, a := range cfg.Agents {
			ps := EffectiveProviders(a)
			lens := LensOf(a)
			method := ResolveSkillInline(lib, lens, home)
			for _, p := range ps {
				name := a.Name
				if len(ps) > 1 {
					name += " · " + p
				}
				runs = append(runs, AgentRun{DisplayName: name, Lens: a.Name, Provider: p, Model: a.Model, PromptLens: ComposeReviewLensPrompt(lens, method, a.Prompt), Lenses: []OrchestratorLens{}})
			}
		}
		return runs
	}
	lenses := []OrchestratorLens{}
	providers := []string{}
	for i, a := range cfg.Agents {
		lens := LensOf(a)
		s := SanitizeLensSlug(lens)
		if s == "" {
			s = fmt.Sprintf("lens%d", i)
		}
		lenses = append(lenses, OrchestratorLens{Name: a.Name, Slug: s, SkillText: ResolveSkillInline(lib, lens, home), Instructions: a.Prompt, ReadOnly: a.Name != "Required checks"})
		for _, p := range EffectiveProviders(a) {
			if !contains(providers, p) {
				providers = append(providers, p)
			}
		}
	}
	for _, p := range providers {
		model := ""
		for _, a := range cfg.Agents {
			if trim(a.Model) != "" && contains(EffectiveProviders(a), p) {
				model = a.Model
				break
			}
		}
		runs = append(runs, AgentRun{DisplayName: fmt.Sprintf("%s · orchestrator (%d lenses)", p, len(lenses)), Provider: p, Model: model, Lenses: append([]OrchestratorLens{}, lenses...)})
	}
	return runs
}
func contains(ss []string, s string) bool {
	for _, v := range ss {
		if v == s {
			return true
		}
	}
	return false
}
func ComposeOrchestratorPrompt(lenses []OrchestratorLens, provider string, path func(string) string, merged string) string {
	// Replace source format tokens in one pass, so user-supplied braces remain literal.
	out := strings.NewReplacer("{provider}", provider, "{{", "{", "}}", "}", "{}", merged).Replace(orchestratorIntro)
	for i, l := range lenses {
		out += fmt.Sprintf("\n--- lens %d: %s (%s) ---\n", i+1, l.Name, l.Slug)
		method := trim(l.SkillText)
		if method == "" && provider == "claude" {
			method = strings.Replace(orchestratorUnresolved, "{}", l.Slug, 1)
		}
		if method != "" {
			out += method + "\n\n"
		}
		if trim(l.Instructions) != "" {
			out += trim(l.Instructions) + "\n"
		}
		if !l.ReadOnly {
			out += orchestratorChecks
		}
		out += strings.Replace(orchestratorOutput, "{}", path(l.Slug), 1)
	}
	return out
}
func TitleCaseLens(s string) string {
	s = strings.NewReplacer("-", " ", "_", " ").Replace(s)
	if s == "" {
		return ""
	}
	r, n := utf8.DecodeRuneInString(s)
	return cases.Upper(language.Und).String(string(r)) + s[n:]
}
func WorkflowReviewConfig(provider string, providers, lenses []string) Config {
	c := DefaultConfig(provider)
	ps := append([]string{}, providers...)
	if len(ps) == 0 {
		ps = []string{provider}
	}
	if len(lenses) == 0 {
		for i := range c.Agents {
			c.Agents[i].Provider = ps[0]
			c.Agents[i].Providers = append([]string{}, ps...)
		}
	} else {
		c.Agents = []AgentConfig{}
		for _, l := range lenses {
			c.Agents = append(c.Agents, AgentConfig{Name: TitleCaseLens(l), Provider: ps[0], Providers: append([]string{}, ps...), Prompt: workflowLensPrompt, Skill: l})
		}
	}
	return c
}
func valueField(v any, k string) (any, bool) {
	switch o := v.(type) {
	case map[string]any:
		x, ok := o[k]
		return x, ok
	case *orderedjson.Object:
		return o.Get(k)
	case orderedjson.Object:
		return o.Get(k)
	}
	return nil, false
}
func stringField(v any, k string) string { x, _ := valueField(v, k); s, _ := x.(string); return s }
func WorkflowReviewConfigFromJSON(provider string, reviewers []any, summarizer any) Config {
	c := DefaultConfig(provider)
	agents := []AgentConfig{}
	for _, r := range reviewers {
		lv, ok := valueField(r, "lens")
		if !ok {
			lv, _ = valueField(r, "skill")
		}
		lens, _ := lv.(string)
		ps := []string{}
		if v, _ := valueField(r, "providers"); v != nil {
			if arr, ok := v.([]any); ok {
				for _, x := range arr {
					if s, ok := x.(string); ok {
						ps = append(ps, s)
					}
				}
			}
		}
		if len(ps) == 0 {
			ps = []string{provider}
		}
		instr := trim(stringField(r, "instructions"))
		if lens == "" && instr == "" {
			continue
		}
		name := stringField(r, "name")
		if name == "" {
			if lens == "" {
				name = "Reviewer"
			} else {
				name = TitleCaseLens(lens)
			}
		}
		prompt := workflowLensPrompt
		if instr != "" {
			prompt += "\n\n--- Reviewer-specific instructions ---\n" + instr
		}
		agents = append(agents, AgentConfig{Name: name, Provider: ps[0], Providers: ps, Model: stringField(r, "model"), Prompt: prompt, Skill: lens})
	}
	if len(agents) > 0 {
		c.Agents = agents
	}
	if p := stringField(summarizer, "provider"); p != "" {
		c.Summarizer.Provider = p
		c.Summarizer.Providers = []string{}
	}
	if v, ok := valueField(summarizer, "model"); ok {
		if s, ok := v.(string); ok {
			c.Summarizer.Model = s
		}
	}
	if s := trim(stringField(summarizer, "instructions")); s != "" {
		c.Summarizer.Prompt += "\n\n--- Additional summarizer guidance ---\n" + s
	}
	return c
}
