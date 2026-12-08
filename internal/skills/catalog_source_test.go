package skills

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func findBundled(t *testing.T, n string) BundledSkill {
	t.Helper()
	for _, s := range ListBundled() {
		if s.Name == n {
			return s
		}
	}
	t.Fatal(n + " notbundled")
	return BundledSkill{}
}
func includes(a []string, s string) bool {
	for _, v := range a {
		if v == s {
			return true
		}
	}
	return false
}
func TestSourceFrontmatterParsesScalars(t *testing.T) {
	b := "---\ndescription: Hunt bugs\ncategory: review\nversion: 3\n---\n# body"
	for _, v := range [][2]string{{"category", "review"}, {"version", "3"}, {"description", "Hunt bugs"}} {
		p := frontmatterValue(b, v[0])
		if p == nil || *p != v[1] {
			t.Fatal(v, p)
		}
	}
	if frontmatterValue(b, "missing") != nil || frontmatterValue("no frontmatter", "version") != nil {
		t.Fatal("absent")
	}
}
func TestSourceSkillSpecMetadataSemverDrivesBundledVersion(t *testing.T) {
	b := "---\nname: okf-authoring\ndescription: Use when authoring OKF bundles.\nmetadata:\n  version: \"3.0.0\"\n---\n# OKF authoring\n"
	if p := frontmatterVersion(b); p == nil || *p != 3 {
		t.Fatal(p)
	}
}
func TestSourceOKFAuthoringBundlesHardStaticEnforcement(t *testing.T) {
	s := findBundled(t, "okf-authoring")
	if s.Version != 3 {
		t.Fatal(s)
	}
	b, ok := BundledBody(s.Name)
	if !ok {
		t.Fatal("body")
	}
	for _, v := range []string{"## Hard static enforcement", "scripts/check_vault.py", "validate_okf.py ROOT --strict"} {
		if !strings.Contains(b, v) {
			t.Fatal(v)
		}
	}
	a := BundledFiles(s.Name)
	for _, v := range []string{"scripts/test_skill_contract.py", "evals/fixtures/static-link-violations/index.md", "evals/fixtures/static-link-violations/broken.md", "evals/fixtures/static-link-violations/targets/index.md"} {
		if !includes(a, v) {
			t.Fatal(v)
		}
	}
	b, ok = BundledFile(s.Name, "evals/evals.json")
	if !ok || !strings.Contains(b, "static-link-enforcement") || !strings.Contains(b, "strict-completion-gate") {
		t.Fatal(b, ok)
	}
}
func TestSourceBundledReviewSkillsAreWellFormed(t *testing.T) {
	s := findBundled(t, "grill")
	if s.Category != "review" {
		t.Fatal(s)
	}
	for _, s := range ListBundled() {
		if s.Description == "" {
			t.Fatal(s.Name + " missingdescription")
		}
		if s.Version < 1 {
			t.Fatal(s.Name + " badversion")
		}
		if s.Category == "" {
			t.Fatal(s.Name + " missingcategory")
		}
	}
}
func TestSourceSkillsReviewerIsBundledAndReadable(t *testing.T) {
	s := findBundled(t, "skills-reviewer")
	if s.Category != "review" {
		t.Fatal(s)
	}
	if s.Version < 1 {
		t.Fatal(s)
	}
	if !strings.Contains(strings.ToLower(s.Description), "skill") {
		t.Fatal(s)
	}
	b, ok := BundledBody(s.Name)
	if !ok || !strings.Contains(b, "# Skills Reviewer") {
		t.Fatal(b, ok)
	}
	a := BundledFiles(s.Name)
	if !includes(a, "SKILL.md") {
		t.Fatal(a)
	}
	if !includes(a, "references/review-rubric.md") {
		t.Fatal(a)
	}
	if _, ok := BundledFile(s.Name, "references/review-rubric.md"); !ok {
		t.Fatal("reference")
	}
	if _, ok := BundledFile(s.Name, "../grill/SKILL.md"); ok {
		t.Fatal("unsafefile")
	}
}
func TestSourceBundledDevelopmentCommitPRSkillsPresent(t *testing.T) {
	for _, n := range []string{"commit-message", "pull-request", "d2-diagram"} {
		s := findBundled(t, n)
		if s.Category != "development" {
			t.Fatal(s)
		}
		if s.Description == "" {
			t.Fatal(s)
		}
	}
	s := findBundled(t, "d2-diagram")
	if !strings.Contains(s.Description, "diagram") {
		t.Fatal(s)
	}
	if !strings.Contains(s.Description, "otto-canvas") {
		t.Fatal(s)
	}
}
func TestSourceReviewerSkillsAreCompletePackages(t *testing.T) {
	for _, n := range []string{"vault-docs-review", "vault-api-review", "vault-data-review", "vault-runtime-review", "vault-evidence-review"} {
		s := findBundled(t, n)
		if s.Category != "development" {
			t.Fatal(s)
		}
		a := BundledFiles(n)
		if !includes(a, "SKILL.md") {
			t.Fatal(n)
		}
		prefix := func(p string) bool {
			for _, v := range a {
				if strings.HasPrefix(v, p) {
					return true
				}
			}
			return false
		}
		if !prefix("references/") {
			t.Fatal(n)
		}
		if !prefix("examples/") {
			t.Fatal(n)
		}
		if !includes(a, "evals/evals.json") {
			t.Fatal(n)
		}
		b, ok := BundledBody(n)
		if !ok || !strings.Contains(b, "JSON") {
			t.Fatal(n)
		}
		if !strings.Contains(b, "[]") {
			t.Fatal(n)
		}
	}
}
func TestSourceBundledSkillTreeMaterializesAllFiles(t *testing.T) {
	d := filepath.Join(t.TempDir(), "skills-reviewer")
	if ok, e := CopyBundledInto("skills-reviewer", d); e != nil || !ok {
		t.Fatal(ok, e)
	}
	for _, p := range []string{"SKILL.md", "references/review-rubric.md", "scripts/skill_review.py", "examples/excellent-skill/SKILL.md"} {
		if st, e := os.Stat(filepath.Join(d, p)); e != nil || !st.Mode().IsRegular() {
			t.Fatal(st, e)
		}
	}
	for _, n := range []string{"../skills-reviewer", "/skills-reviewer"} {
		if ok, e := CopyBundledInto(n, d); e != nil || ok {
			t.Fatal(ok, e)
		}
	}
}
func TestSourceBundledSkillTreeRejectsSymlinkDestination(t *testing.T) {
	r := t.TempDir()
	outside := filepath.Join(r, "outside")
	if e := os.Mkdir(outside, 0700); e != nil {
		t.Fatal(e)
	}
	d := filepath.Join(r, "skill-link")
	if e := os.Symlink(outside, d); e != nil {
		t.Fatal(e)
	}
	_, e := CopyBundledInto("skills-reviewer", d)
	if !errors.Is(e, os.ErrInvalid) {
		t.Fatal(e)
	}
	if _, e := os.Stat(filepath.Join(outside, "SKILL.md")); !os.IsNotExist(e) {
		t.Fatal(e)
	}
}
func TestSourceBundledSkillTreePreservesExecutableScripts(t *testing.T) {
	d := filepath.Join(t.TempDir(), "commit-message")
	if ok, e := CopyBundledInto("commit-message", d); e != nil || !ok {
		t.Fatal(ok, e)
	}
	st, e := os.Stat(filepath.Join(d, "scripts/prepare-commit-context.sh"))
	if e != nil || !st.Mode().IsRegular() {
		t.Fatal(st, e)
	}
	if st.Mode()&0111 == 0 {
		t.Fatal(st.Mode())
	}
}
func TestPinnedCatalogIncludesHiddenSupportFile(t *testing.T) {
	if !includes(BundledFiles("skills-reviewer"), "assets/.gitkeep") {
		t.Fatal("source tracked support file missing from embedded tree")
	}
}
