package contextengine

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"otto/internal/workspacehttp"
)

type artifact struct {
	source, dest, body string
	copy               bool
}
type filePlan struct{ path, body string }
type providerPlan struct {
	provider, bundle, skillsDir string
	skipped                     bool
	skills                      []Skill
	soul                        *string
	artifacts                   []artifact
	instruction, hooks          *filePlan
}

func contextFile(provider string) string {
	if provider == "agy" {
		return "AGENTS.md"
	}
	return "CONTEXT.md"
}
func skillsSubdir(provider string) string {
	switch provider {
	case "claude":
		return ".claude/skills"
	case "agy":
		return ".agents/skills"
	case "codex":
		return "codex-home/skills"
	}
	return "skills"
}
func (e *Engine) plan(c workspacehttp.ContextConfig, cwd, provider string) (providerPlan, error) {
	p := providerPlan{provider: provider, skills: []Skill{}, artifacts: []artifact{}}
	switch provider {
	case "claude", "codex", "agy", "grok":
	default:
		p.skipped = true
		return p, nil
	}
	if c.Skills == nil {
		p.skills = e.o.Library.ListSkills()
	} else {
		for _, name := range *c.Skills {
			if s := e.o.Library.GetSkill(name); s != nil {
				p.skills = append(p.skills, *s)
			}
		}
	}
	if c.Soul != nil {
		v := *c.Soul
		p.soul = &v
	} else {
		p.soul = e.o.Library.DefaultSoul()
	}
	p.bundle = e.BundleDir(provider, cwd)
	p.skillsDir = filepath.Join(p.bundle, skillsSubdir(provider))
	for _, skill := range p.skills {
		dest := filepath.Join(p.skillsDir, skill.Name)
		source, ok := e.o.Library.SkillDir(skill.Name)
		copy := false
		if ok {
			info, err := os.Stat(source)
			copy = err == nil && info.IsDir()
		}
		p.artifacts = append(p.artifacts, artifact{source, dest, skill.Body, copy})
	}
	block, err := e.block(c, cwd, p.soul, p.skills, p.skillsDir, provider == "codex" || provider == "grok")
	if err != nil {
		return providerPlan{}, err
	}
	p.instruction = &filePlan{filepath.Join(p.bundle, contextFile(provider)), block}
	if provider == "claude" {
		p.hooks = &filePlan{filepath.Join(p.bundle, "settings.json"), claudeHooks()}
	}
	return p, nil
}
func (e *Engine) block(c workspacehttp.ContextConfig, cwd string, soul *string, skills []Skill, skillsDir string, index bool) (string, error) {
	sections := []string{}
	if soul != nil {
		if s := e.o.Library.GetSoul(*soul); s != nil {
			sections = append(sections, "## Soul\n\n"+strings.TrimRightFunc(s.Body, func(r rune) bool { return strings.TrimSpace(string(r)) == "" }))
		}
	}
	if index && len(skills) > 0 {
		buf := "## Skills\n\nThe following skills are available. When one is relevant to your task, read its full instructions from the referenced file before you start, then follow them."
		for _, s := range skills {
			buf += "\n\n### " + s.Name
			if desc := strings.TrimSpace(s.Description); desc != "" {
				buf += "\n\n" + desc
			}
			buf += "\n\nFull instructions: `" + filepath.Join(skillsDir, s.Name, "SKILL.md") + "`"
		}
		sections = append(sections, buf)
	}
	if extra := strings.TrimSpace(c.ExtraContextMD); extra != "" {
		sections = append(sections, "## Context\n\n"+extra)
	}
	for _, entry := range [][2]string{{"Workspace goal", c.GoalMD}, {"Workspace memory", c.MemoryMD}, {"Workspace decisions", c.DecisionsMD}} {
		if text := strings.TrimSpace(entry[1]); text != "" {
			sections = append(sections, "## "+entry[0]+"\n\n"+text)
		}
	}
	for _, entry := range []struct {
		label string
		items []string
	}{{"Workspace references", c.References}, {"Workspace artifacts", c.Artifacts}} {
		if len(entry.items) > 0 {
			list := make([]string, len(entry.items))
			for i, item := range entry.items {
				list[i] = "- " + item
			}
			sections = append(sections, "## "+entry.label+"\n\n"+strings.Join(list, "\n"))
		}
	}
	if rules := strings.TrimSpace(c.RepoRulesMD); rules != "" {
		sections = append(sections, "## Repo Rules (from code review)\n\n"+rules)
	}
	if c.IncludeMemory {
		home, ok := e.o.Env("HOME")
		if !ok || home == "" {
			home = "/"
		}
		if mem, ok := readText(filepath.Join(home, ".claude", "projects", EncodeCWD(cwd), "memory", "MEMORY.md")); ok {
			if mem = strings.TrimSpace(mem); mem != "" {
				sections = append(sections, "## Memory\n\n"+mem)
			}
		}
	}
	if c.IncludeRepoMap {
		if e.o.RepoMap == nil {
			return "", fmt.Errorf("contextengine: repo-map engine unavailable")
		}
		limit := uint64(100)
		if c.RepoMapMaxLines != nil {
			limit = *c.RepoMapMaxLines
		}
		if text, ok := e.o.RepoMap(cwd, limit); ok {
			if text = strings.TrimSpace(text); text != "" {
				sections = append(sections, "## Repo Map (most-referenced symbols)\n\n```\n"+text+"\n```")
			}
		}
	}
	block := strings.Join(sections, "\n\n")
	lines := rustLines(block)
	if len(lines) <= 1000 {
		return block, nil
	}
	dropped := len(lines) - 998
	return strings.Join(lines[:998], "\n") + fmt.Sprintf("\n\n_[Otto trimmed %d line(s) to keep injected context within 1000 lines — tighten the soul, skills, repo rules, or memory. Your own repo CLAUDE.md/AGENTS.md is unaffected.]_", dropped), nil
}

const hookCommand = `[ -n "$OTTO_INGEST_TOKEN" ] && curl -sS -m 3 -X POST "$OTTO_INGEST_BASE/api/v1/ingest/claude" -H "X-Otto-Session: $OTTO_SESSION_ID" -H "X-Otto-Token: $OTTO_INGEST_TOKEN" -H "Content-Type: application/json" --data-binary @- >/dev/null 2>&1; exit 0`

func claudeHooks() string {
	hooks := map[string]any{}
	for _, event := range []string{"PostToolUse", "UserPromptSubmit", "SessionStart", "Stop", "Notification"} {
		group := map[string]any{"hooks": []any{map[string]any{"type": "command", "command": hookCommand, "timeout": 5}}}
		if event == "PostToolUse" {
			group["matcher"] = "*"
		}
		hooks[event] = []any{group}
	}
	return pretty(map[string]any{"hooks": hooks})
}
func copyDir(src, dest string) ([]string, error) {
	out := []string{}
	if err := os.MkdirAll(dest, 0777); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		sp, dp := filepath.Join(src, entry.Name()), filepath.Join(dest, entry.Name())
		info, err := os.Stat(sp)
		if err != nil {
			return nil, err
		}
		if info.IsDir() {
			children, err := copyDir(sp, dp)
			if err != nil {
				return nil, err
			}
			out = append(out, children...)
		} else {
			raw, err := os.ReadFile(sp)
			if err != nil {
				return nil, err
			}
			if err = os.WriteFile(dp, raw, 0666); err != nil {
				return nil, err
			}
			if filepath.Ext(dp) == ".sh" {
				if err = os.Chmod(dp, 0755); err != nil {
					return nil, err
				}
			}
			out = append(out, dp)
		}
	}
	return out, nil
}
func (e *Engine) execute(p providerPlan) workspacehttp.MaterializeProviderResult {
	result := workspacehttp.MaterializeProviderResult{Provider: p.provider, FilesWritten: []string{}, Skipped: p.skipped}
	if p.skipped {
		return result
	}
	names := make([]string, 0, len(p.skills))
	for i, skill := range p.skills {
		names = append(names, skill.Name)
		a := p.artifacts[i]
		if a.copy {
			if _, err := os.Stat(a.dest); err == nil {
				if err = os.RemoveAll(a.dest); err != nil {
					e.warn(a.dest, err)
					continue
				}
			}
			files, err := copyDir(a.source, a.dest)
			if err != nil {
				e.warn(a.source, err)
			} else {
				result.FilesWritten = append(result.FilesWritten, files...)
			}
		} else {
			if err := os.MkdirAll(a.dest, 0777); err != nil {
				e.warn(a.dest, err)
				continue
			}
			path := filepath.Join(a.dest, "SKILL.md")
			if err := os.WriteFile(path, []byte(a.body), 0666); err != nil {
				e.warn(path, err)
			} else {
				result.FilesWritten = append(result.FilesWritten, path)
			}
		}
	}
	for _, old := range ReadManifest(p.skillsDir) {
		active := false
		for _, name := range names {
			if old == name {
				active = true
				break
			}
		}
		if !active {
			dir := filepath.Join(p.skillsDir, old)
			e.warn(dir, os.RemoveAll(dir))
		}
	}
	if err := WriteManifest(p.skillsDir, names); err != nil {
		e.warn(p.skillsDir, err)
	} else {
		result.FilesWritten = append(result.FilesWritten, filepath.Join(p.skillsDir, ".otto-managed.json"))
	}
	for _, file := range []*filePlan{p.instruction, p.hooks} {
		if file == nil {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(file.path), 0777); err != nil {
			e.warn(file.path, err)
			continue
		}
		if err := os.WriteFile(file.path, []byte(file.body), 0666); err != nil {
			e.warn(file.path, err)
		} else {
			result.FilesWritten = append(result.FilesWritten, file.path)
		}
	}
	return result
}
func planFile(path, kind, enforcement, body string) workspacehttp.PlanFile {
	lines := rustLines(body)
	truncated := len(lines) > 12
	if truncated {
		lines = lines[:12]
	}
	return workspacehttp.PlanFile{Path: path, Kind: kind, Enforcement: enforcement, Size: uint64(len(body)), FirstLines: strings.Join(lines, "\n"), Truncated: truncated}
}
func describe(p providerPlan) workspacehttp.PreviewProvider {
	out := workspacehttp.PreviewProvider{Provider: p.provider, Skipped: p.skipped, Skills: []workspacehttp.PlanSkill{}, Files: []workspacehttp.PlanFile{}}
	if p.skipped {
		return out
	}
	out.Soul = p.soul
	for _, a := range p.artifacts {
		if a.copy {
			var walk func(string)
			walk = func(dir string) {
				entries, err := os.ReadDir(dir)
				if err != nil {
					return
				}
				for _, entry := range entries {
					path := filepath.Join(dir, entry.Name())
					info, err := os.Stat(path)
					if err != nil {
						continue
					}
					if info.IsDir() {
						walk(path)
					} else {
						rel, err := filepath.Rel(a.source, path)
						if err != nil {
							continue
						}
						body, _ := readText(path)
						kind := "skill_asset"
						if rel == "SKILL.md" {
							kind = "skill"
						}
						out.Files = append(out.Files, planFile(filepath.Join(a.dest, rel), kind, "advisory", body))
					}
				}
			}
			walk(a.source)
		} else {
			out.Files = append(out.Files, planFile(filepath.Join(a.dest, "SKILL.md"), "skill", "advisory", a.body))
		}
	}
	names := make([]string, 0, len(p.skills))
	for _, s := range p.skills {
		names = append(names, s.Name)
		out.Skills = append(out.Skills, workspacehttp.PlanSkill{Name: s.Name, Description: s.Description, Version: s.Version})
	}
	out.Files = append(out.Files, planFile(filepath.Join(p.skillsDir, ".otto-managed.json"), "manifest", "advisory", manifest(names)))
	if p.instruction != nil {
		out.GeneratedInstructions = p.instruction.body
		name := filepath.Base(p.instruction.path)
		out.InstructionsFileName = &name
		out.Files = append(out.Files, planFile(p.instruction.path, "instructions", "advisory", p.instruction.body))
	}
	if p.hooks != nil {
		text := p.hooks.body
		out.GeneratedHooks = &text
		out.Files = append(out.Files, planFile(p.hooks.path, "hooks", "enforced", text))
	}
	return out
}
