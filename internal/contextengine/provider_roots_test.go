package contextengine

import "testing"

func TestSourceProviderSkillRootUsesCapturedRawHomeAndRecognizedProviders(t *testing.T) {
	for _, c := range []struct {
		home, codex, provider, want string
		ok                          bool
	}{{"/h", "", "claude", "/h/.claude/skills", true}, {"/h", "", "agy", "/h/.gemini/skills", true}, {"/h", "", "codex", "/h/.codex/skills", true}, {"/h/link/../raw", "relative//codex", "codex", "relative//codex/skills", true}, {"", "/else", "codex", "", false}, {"/h", "", "unknown", "", false}, {"/h\xff", "", "claude", "", false}, {"/h", "bad\xff", "codex", "/h/.codex/skills", true}} {
		got, ok := ProviderSkillRoot(c.home, c.codex, c.provider)
		if got != c.want || ok != c.ok {
			t.Fatal(c, got, ok)
		}
	}
}
