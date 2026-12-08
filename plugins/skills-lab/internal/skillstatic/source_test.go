package skillstatic

import (
	"os"
	"path/filepath"
	"testing"
)

func hasCode(t *testing.T, dir, code string, want bool) {
	t.Helper()
	r := Review(dir)
	found := false
	for _, f := range r.Findings {
		found = found || f.Code == code
	}
	if found != want {
		t.Fatalf("%s present=%v want%v: %+v", code, found, want, r)
	}
}
func pkg(t *testing.T, files map[string]string) string {
	t.Helper()
	d := filepath.Join(t.TempDir(), "probe")
	for n, b := range files {
		p := filepath.Join(d, n)
		if e := os.MkdirAll(filepath.Dir(p), 0700); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(p, []byte(b), 0600); e != nil {
			t.Fatal(e)
		}
	}
	return d
}

const head = "---\nname: probe\ndescription: Reviews probe packages for citation integrity when asked to audit a probe skill; do not use for generic review.\n---\n\n# Probe\n\n## Workflow\n\n1. Step one.\n\n## Output format\n\nA verdict.\n\n## Example\n\nPositive example above; non-trigger: do not use for prose.\n"

func TestSourceGoodFocusedIsReady(t *testing.T) {
	d := "testdata/good-focused"
	r := Review(d)
	if r.Verdict != "Ready" {
		t.Fatalf("%+v", r)
	}
	if r.AverageScore < 4 {
		t.Fatal(r.AverageScore)
	}
	hasCode(t, d, "NO_EXAMPLES", false)
}
func TestSourceBadBloatedDoNotPublish(t *testing.T) {
	d := "testdata/bad-bloated"
	if r := Review(d); r.Verdict != "Do not publish" {
		t.Fatal(r)
	}
	hasCode(t, d, "SKILL_MD_TOO_LONG", true)
	hasCode(t, d, "GENERIC_DESCRIPTION", true)
}
func TestSourceBadConflictsDoNotPublish(t *testing.T) {
	d := "testdata/bad-conflicts"
	if r := Review(d); r.Verdict != "Do not publish" {
		t.Fatal(r)
	}
	hasCode(t, d, "ASK_CONFLICT", true)
}
func TestSourceBadNoExamplesReadyWithFixes(t *testing.T) {
	d := "testdata/bad-no-examples"
	if r := Review(d); r.Verdict != "Ready with fixes" {
		t.Fatal(r)
	}
	hasCode(t, d, "NO_EXAMPLES", true)
}
func TestSourceBadScriptRiskDoNotPublish(t *testing.T) {
	d := "testdata/bad-script-risk"
	if r := Review(d); r.Verdict != "Do not publish" {
		t.Fatal(r)
	}
	hasCode(t, d, "RISKY_SCRIPT_PATTERN", true)
}
func TestSourceMissingSkillMDIsCritical(t *testing.T) {
	d := t.TempDir()
	if r := Review(d); r.Verdict != "Do not publish" {
		t.Fatal(r)
	}
	hasCode(t, d, "MISSING_SKILL_MD", true)
}
func TestSourceCitedReferenceThatExistsIsNotFlagged(t *testing.T) {
	d := pkg(t, map[string]string{"SKILL.md": head + "\nSee `references/notes.md`.\n", "references/notes.md": "notes"})
	hasCode(t, d, "CITED_REFERENCE_MISSING", false)
}
func TestSourceCitedReferenceThatIsAbsentIsHigh(t *testing.T) {
	d := pkg(t, map[string]string{"SKILL.md": head + "\nSee `references/gone.md`.\n", "references/notes.md": "notes"})
	for _, f := range Review(d).Findings {
		if f.Code == "CITED_REFERENCE_MISSING" {
			if f.Severity != "High" {
				t.Fatal(f)
			}
			if f.Evidence != "references/gone.md" {
				t.Fatal(f)
			}
			return
		}
	}
	t.Fatal("finding")
}
func TestSourcePathsInsideCodeFencesAreIgnored(t *testing.T) {
	d := pkg(t, map[string]string{"SKILL.md": head + "\n```bash\ncat /nope/does-not-exist-xyz/file.md\n```\n"})
	hasCode(t, d, "DEAD_PATH", false)
}
func TestSourceDeadAbsolutePathInProseIsFlagged(t *testing.T) {
	d := pkg(t, map[string]string{"SKILL.md": head + "\nRead /nope/does-not-exist-xyz/file.md before starting.\n"})
	for _, f := range Review(d).Findings {
		if f.Code == "DEAD_PATH" {
			if f.Severity != "Medium" {
				t.Fatal(f)
			}
			if f.Evidence != "/nope/does-not-exist-xyz/file.md" {
				t.Fatal(f)
			}
			return
		}
	}
	t.Fatal("finding")
}
func TestSourceAPIRouteFragmentsAreNotPaths(t *testing.T) {
	d := pkg(t, map[string]string{"SKILL.md": head + "\nCall /api/v1 then /auth/me, and POST /invoices/generate/1.0.0 plus /games/1.0/view/detailed when done.\n"})
	hasCode(t, d, "DEAD_PATH", false)
}
func TestSourcePlaceholderAndURLPathsAreIgnored(t *testing.T) {
	d := pkg(t, map[string]string{"SKILL.md": head + "\nRun it on <skill-root>/SKILL.md, see /path/to/thing.md and https://example.com/docs/guide.md for details.\n"})
	hasCode(t, d, "DEAD_PATH", false)
}
func TestSourceProhibitionHeavyFiresLowWithoutMovingScore(t *testing.T) {
	rules := "You MUST do it. NEVER skip. ALWAYS check. MUST verify. NEVER guess. ALWAYS report. MUST log. NEVER cache. ALWAYS retry. MUST close. NEVER inline. ALWAYS flush.\n"
	a := pkg(t, map[string]string{"SKILL.md": head + "\n" + rules})
	b := pkg(t, map[string]string{"SKILL.md": head + "\nDo it, and check the result.\n"})
	heavy, light := Review(a), Review(b)
	hasCode(t, a, "PROHIBITION_HEAVY", true)
	hasCode(t, b, "PROHIBITION_HEAVY", false)
	score := func(dir string) uint8 {
		for _, s := range Review(dir).Scorecard {
			if s.Area == "bloat_control" {
				return s.Score
			}
		}
		t.Fatal("missing bloat")
		return 0
	}
	if score(a) != score(b) {
		t.Fatal("score changed")
	}
	if heavy.Verdict != light.Verdict {
		t.Fatal("verdict changed")
	}
}
func TestSourceDirectivesWithReasonsDoNotFire(t *testing.T) {
	rules := "You MUST do it because it breaks otherwise. NEVER skip, because the reason is data loss. ALWAYS check so that state stays valid. MUST verify because retries are unsafe otherwise. NEVER guess — the reason is silent corruption. ALWAYS report so that operators see it. MUST log because audits need it. NEVER cache, otherwise reads go stale. ALWAYS retry so that flakes clear. MUST close because handles leak. NEVER inline, otherwise diffs explode. ALWAYS flush because buffers drop.\n"
	d := pkg(t, map[string]string{"SKILL.md": head + "\n" + rules})
	hasCode(t, d, "PROHIBITION_HEAVY", false)
}
