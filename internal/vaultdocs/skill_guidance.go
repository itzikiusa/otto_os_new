package vaultdocs

import (
	"otto/internal/contextengine"
	"otto/internal/review"
	"otto/internal/skills"
	"otto/internal/transcript"
	"strings"
)

// SkillFallbacks uses the shared actual library/operator/bundled resolver.
func SkillFallbacks(library *contextengine.Library, names []string, home string) map[string]string {
	var capturedHome *string
	if home != "" {
		capturedHome = &home
	}
	return SkillFallbacksWithHome(library, names, capturedHome)
}

// SkillFallbacksWithHome carries source HOME presence to the actual shared
// resolver, including a present-empty relative operator skill directory.
func SkillFallbacksWithHome(library *contextengine.Library, names []string, capturedHome *string) map[string]string {
	out := map[string]string{}
	for _, name := range names {
		body := review.ResolveSkillInlineWithHome(library, name, capturedHome)
		if body == "" {
			body, _ = skills.BundledBody(name)
		}
		if body != "" {
			out[name] = body
		}
	}
	return out
}
func StagedPackageRoot(staged *contextengine.StagedSkillPackages) *string {
	if staged == nil {
		return nil
	}
	root := staged.Root
	return &root
}

// SkillGuidance preserves native Claude invocation and explicit file manifests
// for other providers, inlining bodies only for packages that failed staging.
func SkillGuidance(provider string, staged *contextengine.StagedSkillPackages, names []string, fallback map[string]string) *string {
	if len(names) == 0 {
		return nil
	}
	selected := []string{}
	missing := []string{}
	for _, name := range names {
		present := false
		if staged != nil {
			_, present = staged.Files[name]
		}
		if present {
			selected = append(selected, name)
		} else if body, ok := fallback[name]; ok {
			missing = append(missing, body)
		}
	}
	sections := []string{}
	if len(selected) > 0 {
		if provider == "claude" {
			sections = append(sections, "Skills staged for this task: "+strings.Join(selected, ", ")+". You must invoke each relevant skill before writing.")
		} else {
			root := transcript.JoinPath(staged.Root, "skills")
			files := []string{}
			for _, name := range selected {
				for _, path := range staged.Files[name] {
					files = append(files, name+"/"+path)
				}
			}
			sections = append(sections, "AUTHORING SKILL PACKAGES are available at `"+root+"`. Before working, read each selected skill's `SKILL.md`, then read only the references/examples it directs you to; run its scripts when the workflow requires them. Package files:\n- "+strings.Join(files, "\n- "))
		}
	}
	if len(missing) > 0 {
		sections = append(sections, strings.Join(missing, "\n\n---\n\n"))
	}
	if len(sections) == 0 {
		return nil
	}
	out := strings.Join(sections, "\n\n")
	return &out
}
