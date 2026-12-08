package proof

import "strings"

// IsRiskyFile mirrors source path-segment, extension and ASCII word matching.
// In particular, oauth_config is not matched by the source's actual word list.
func IsRiskyFile(path string) bool {
	lower := sourceLower(path)
	segments := strings.Split(lower, "/")
	for _, segment := range segments {
		if segment == "migrations" || segment == ".github" {
			return true
		}
	}
	base := segments[len(segments)-1]
	if strings.HasSuffix(lower, ".sql") {
		return true
	}
	switch base {
	case "cargo.lock", "package-lock.json", "yarn.lock", "pnpm-lock.yaml":
		return true
	}
	words := strings.FieldsFunc(base, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9')
	})
	for _, word := range words {
		switch word {
		case "auth", "rbac", "keychain", "netguard", "policy", "secret", "secrets", "password", "passwords", "crypto", "token", "tokens", "credential", "credentials":
			return true
		}
	}
	return false
}

func ClassifyTestKind(command string) string {
	lower := sourceLower(command)
	for _, needle := range []string{"clippy", "vet", "svelte-check", "lint"} {
		if strings.Contains(lower, needle) {
			return "lint"
		}
	}
	if strings.Contains(lower, "build") || strings.Contains(lower, "compile") {
		return "build"
	}
	return "test"
}

func PRShouldBlock(status ProofStatus, allowUnproven bool) bool {
	return status != StatusPassed && status != StatusWaived && !allowUnproven
}
