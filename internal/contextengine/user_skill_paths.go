package contextengine

import (
	"otto/internal/transcript"
	"unicode/utf8"
)

// ProviderSkillDirs is the source ordered registry resolution over one captured
// environment. tempDir is the host's explicit temporary fallback; no live env
// or process filesystem discovery occurs here.
func ProviderSkillDirs(env func(string) (string, bool), tempDir string) []string {
	get := func(k string) (string, bool) { v, ok := env(k); return v, ok && v != "" && utf8.ValidString(v) }
	home, hasHome := get("HOME")
	out := []string{}
	if hasHome {
		out = append(out, transcript.JoinPath(home, ".claude", "skills"))
	}
	codex, ok := get("CODEX_HOME")
	if !ok {
		base := tempDir
		if hasHome {
			base = home
		}
		codex = transcript.JoinPath(base, ".codex")
	}
	out = append(out, transcript.JoinPath(codex, "skills"))
	if hasHome {
		out = append(out, transcript.JoinPath(home, ".gemini", "skills"))
	}
	return out
}
