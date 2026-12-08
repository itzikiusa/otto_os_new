package contextengine

import (
	"reflect"
	"testing"
)

func TestSourceProviderSkillDirsUseCapturedOrderedRawRootsAndFallback(t *testing.T) {
	env := map[string]string{"HOME": "/private/link/../owned", "CODEX_HOME": "/private/codex/../raw"}
	lookup := func(k string) (string, bool) { v, ok := env[k]; return v, ok }
	want := []string{"/private/link/../owned/.claude/skills", "/private/codex/../raw/skills", "/private/link/../owned/.gemini/skills"}
	if got := ProviderSkillDirs(lookup, "/private/tmp"); !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
	delete(env, "CODEX_HOME")
	want[1] = "/private/link/../owned/.codex/skills"
	if got := ProviderSkillDirs(lookup, "/private/tmp"); !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
	env["HOME"] = ""
	if got := ProviderSkillDirs(lookup, "/private/tmp"); !reflect.DeepEqual(got, []string{"/private/tmp/.codex/skills"}) {
		t.Fatal(got)
	}
	env["HOME"] = "\xff"
	env["CODEX_HOME"] = "\xff"
	if got := ProviderSkillDirs(lookup, "/private/tmp"); !reflect.DeepEqual(got, []string{"/private/tmp/.codex/skills"}) {
		t.Fatal(got)
	}
}
