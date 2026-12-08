package vaultdocs

import (
	"os"
	"otto/internal/contextengine"
	"otto/internal/review"
	"strings"
	"testing"
)

func TestSourceSkillPackageGuidanceProviderNativeAndNeutral(t *testing.T) {
	s := &contextengine.StagedSkillPackages{Root: "/tmp/staged-skills", Files: map[string][]string{"okf-authoring": {"SKILL.md", "references/spec.md"}}}
	names := []string{"okf-authoring"}
	fallback := map[string]string{"okf-authoring": "method"}
	p := SkillGuidance("codex", s, names, fallback)
	if p == nil || !strings.Contains(*p, "okf-authoring/SKILL.md") || !strings.Contains(*p, "references/spec.md") || strings.Contains(*p, "method") {
		t.Fatal(p)
	}
	p = SkillGuidance("claude", s, names, fallback)
	if p == nil || !strings.Contains(*p, "invoke") || !strings.Contains(*p, "okf-authoring") || strings.Contains(*p, "references/spec.md") {
		t.Fatal(p)
	}
}
func TestSourcePartialStagingInlinesOnlyFailedPackages(t *testing.T) {
	s := &contextengine.StagedSkillPackages{Root: "/tmp/staged-skills", Files: map[string][]string{"okf-authoring": {"SKILL.md"}}}
	names := []string{"okf-authoring", "jira-story-writer"}
	fallback := map[string]string{"okf-authoring": "OKF BODY", "jira-story-writer": "JIRA BODY"}
	for _, provider := range []string{"codex", "claude"} {
		p := SkillGuidance(provider, s, names, fallback)
		if p == nil || !strings.Contains(*p, "JIRA BODY") || strings.Contains(*p, "OKF BODY") {
			t.Fatal(p)
		}
	}
}
func TestAdditionalSkillGuidanceOrderAndFallbackUsesActualResolver(t *testing.T) {
	tmp := t.TempDir()
	lib := contextengine.NewLibrary(tmp + "/library")
	if e := lib.PutSkill("custom", "library body"); e != nil {
		t.Fatal(e)
	}
	if e := os.MkdirAll(tmp+"/home/.claude/skills/home-only", 0777); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(tmp+"/home/.claude/skills/home-only/SKILL.md", []byte("HOME BODY"), 0666); e != nil {
		t.Fatal(e)
	}
	names := []string{"custom", "home-only", "missing-private-fixture"}
	f := SkillFallbacks(lib, names, tmp+"/home")
	if len(f) != 2 || f["custom"] != review.ResolveSkillInline(lib, "custom", tmp+"/home") || f["home-only"] != "HOME BODY" {
		t.Fatal(f)
	}
	p := SkillGuidance("custom", nil, names, f)
	if p == nil || *p != f["custom"]+"\n\n---\n\nHOME BODY" {
		t.Fatal(p)
	}
	if SkillGuidance("claude", nil, nil, f) != nil || SkillGuidance("codex", nil, []string{"missing"}, nil) != nil {
		t.Fatal("expected no guidance")
	}
	if StagedPackageRoot(nil) != nil {
		t.Fatal("root")
	}
	s := &contextengine.StagedSkillPackages{Root: "raw/root", Files: map[string][]string{}}
	if p := StagedPackageRoot(s); p == nil || *p != "raw/root" {
		t.Fatal(p)
	}
}
