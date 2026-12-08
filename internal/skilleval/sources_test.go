package skilleval

import (
	"context"
	"otto/internal/transcript"
	"strings"
	"testing"
)

func TestSourceFrontmatterDescriptionUsesLinesQuotesAndUnicodeCap(t *testing.T) {
	for _, c := range []struct{ body, want string }{{"description: nope", ""}, {"\r\n---\ndescription: nope", ""}, {" --- \r\n description: 'hello: world' \r\n---", "hello: world"}, {"---\ndescription: \"quoted\"\n---", "quoted"}, {"---\ndescription: 'unmatched\n---", "'unmatched"}, {"---\n---\ndescription: nope", ""}, {"---\ndescription: " + strings.Repeat("💡", 201) + "\n---", strings.Repeat("💡", 200)}} {
		if got := parseFrontmatterDescription(c.body); got != c.want {
			t.Fatalf("%q=%q want%q", c.body, got, c.want)
		}
	}
}
func TestRuntimeSourcesUsesCapturedProviderRootsAndSafeDirectories(t *testing.T) {
	r, u, ws := evalRuntimeFixture(t)
	home := t.TempDir()
	codex := t.TempDir()
	r.o.ProviderHome = &home
	r.o.Roots.CodexHome = &codex
	sourceWrite(t, transcript.JoinPath(home, ".claude", "skills", "caseOK", "SKILL.md"), "---\ndescription: 'Claude'\n---")
	sourceWrite(t, transcript.JoinPath(codex, "skills", "codex", "SKILL.md"), "---\ndescription: Codex\n---")
	sourceWrite(t, transcript.JoinPath(home, ".gemini", "skills", "gemini", "SKILL.md"), "---\ndescription: Gemini\n---")
	sourceWrite(t, transcript.JoinPath(home, ".claude", "skills", "bad name", "SKILL.md"), "bad")
	if e := r.o.Library.PutSkill("library", "---\ndescription: Library\n---\nbody"); e != nil {
		t.Fatal(e)
	}
	got, e := r.Sources(context.Background(), u, ws.ID)
	if e != nil {
		t.Fatal(e)
	}
	if len(got.Sources) != 4 || got.Sources[0].Kind != "library" {
		t.Fatal(got)
	}
	names := map[string]string{}
	for _, s := range got.Sources {
		names[s.Name] = s.Description
	}
	if names["caseOK"] != "Claude" || names["codex"] != "Codex" || names["gemini"] != "Gemini" {
		t.Fatal(got)
	}
	r.o.ProviderHome = nil
	got, e = r.Sources(context.Background(), u, ws.ID)
	if e != nil || len(got.Sources) != 1 {
		t.Fatal(got, e)
	}
}
