package contextengine

import (
	"otto/internal/transcript"
	"unicode/utf8"
)

// ProviderSkillRoot is source provider_skills::provider_root over captured
// environment values. Paths retain OS component resolution and are not cleaned.
func ProviderSkillRoot(home, codexHome, provider string) (string, bool) {
	if provider != "claude" && provider != "codex" && provider != "agy" {
		return "", false
	}
	if home == "" || !utf8.ValidString(home) {
		return "", false
	}
	base := transcript.JoinPath(home, "."+provider)
	if provider == "agy" {
		base = transcript.JoinPath(home, ".gemini")
	}
	if provider == "codex" && codexHome != "" && utf8.ValidString(codexHome) {
		base = codexHome
	}
	return transcript.JoinPath(base, "skills"), true
}
