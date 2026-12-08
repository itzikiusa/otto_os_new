// Package provideraccounts isolates subscription launches and status checks.
// No provider credentials are read by this package.
package provideraccounts

import (
	"os"
	"path/filepath"
	"strings"

	"otto/internal/accountsrepo"
	"otto/internal/core"
)

type EnvVar struct {
	Key   string
	Value string
}
type CommandSpec struct {
	Program string
	Args    []string
	Cwd     *string
	Env     []EnvVar
}
type EnvironmentLookup func(string) (string, bool)

func invalid(detail string) error { return core.Error{Kind: core.Invalid, Detail: detail} }
func AccountHome(root, id string) (string, error) {
	if id == "" || id == "." || id == ".." || strings.ContainsAny(id, "/\\\x00") {
		return "", invalid("invalid provider account ID")
	}
	return filepath.Join(root, id), nil
}
func PrepareHome(home string) error {
	if info, e := os.Lstat(home); e == nil && info.Mode()&os.ModeSymlink != 0 {
		return invalid("provider account home must not be a symlink")
	}
	if e := os.MkdirAll(home, 0700); e != nil {
		return core.Error{Kind: core.Internal, Detail: "create provider account home: " + e.Error()}
	}
	return nil
}
func LoginArgs(provider string) ([]string, error) {
	switch provider {
	case "claude":
		return []string{"auth", "login", "--claudeai"}, nil
	case "codex":
		return []string{"login"}, nil
	default:
		return nil, invalid("subscription accounts support Claude and Codex")
	}
}

var alternateAuth = []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN", "OPENAI_API_KEY", "CODEX_API_KEY", "CODEX_ACCESS_TOKEN"}

func alternate(key string) bool {
	for _, k := range alternateAuth {
		if key == k {
			return true
		}
	}
	return false
}

// ApplyAccount validates before modifying spec, then wraps argv directly with
// /usr/bin/env. Credential values never enter a shell string.
func ApplyAccount(spec *CommandSpec, account accountsrepo.ProviderAccount, home string, inherited EnvironmentLookup) error {
	if e := ValidateAccount(*spec, account, inherited); e != nil {
		return e
	}
	env := make([]EnvVar, 0, len(spec.Env)+1)
	for _, v := range spec.Env {
		if !alternate(v.Key) && v.Key != "CLAUDE_CONFIG_DIR" && v.Key != "CODEX_HOME" {
			env = append(env, v)
		}
	}
	key := "CODEX_HOME"
	if account.Provider == "claude" {
		key = "CLAUDE_CONFIG_DIR"
	}
	env = append(env, EnvVar{key, home})
	args := make([]string, 0, len(alternateAuth)*2+len(spec.Args)+5)
	for _, k := range alternateAuth {
		args = append(args, "-u", k)
	}
	args = append(args, spec.Program)
	if account.Provider == "codex" {
		args = append(args, "-c", `forced_login_method="chatgpt"`, "-c", `cli_auth_credentials_store="keyring"`)
	}
	args = append(args, spec.Args...)
	spec.Program = "/usr/bin/env"
	spec.Args = args
	spec.Env = env
	return nil
}
func ValidateAccount(spec CommandSpec, account accountsrepo.ProviderAccount, inherited EnvironmentLookup) error {
	if inherited == nil {
		inherited = os.LookupEnv
	}
	for _, key := range []string{"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY", "ANTHROPIC_BASE_URL", "OPENAI_BASE_URL"} {
		value, present := "", false
		for i := len(spec.Env) - 1; i >= 0; i-- {
			if spec.Env[i].Key == key {
				value, present = spec.Env[i].Value, true
				break
			}
		}
		if !present {
			value, present = inherited(key)
		}
		if present && strings.TrimSpace(value) != "" && value != "0" && !asciiFalse(value) {
			return invalid("subscription profile conflicts with " + key + "; use the default CLI account or resolve the provider routing policy before selecting this profile")
		}
	}
	if account.Provider != "codex" {
		return nil
	}
	for i := 0; i < len(spec.Args); i++ {
		arg := spec.Args[i]
		var config string
		switch {
		case arg == "-c" || arg == "--config":
			if i+1 < len(spec.Args) {
				i++
				config = spec.Args[i]
			}
		case strings.HasPrefix(arg, "--config="):
			config = strings.TrimPrefix(arg, "--config=")
		case strings.HasPrefix(arg, "-c") && len(arg) > 2:
			config = arg[2:]
		}
		key, value, ok := strings.Cut(config, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		expected, check := "", true
		switch key {
		case "forced_login_method":
			expected = "chatgpt"
		case "cli_auth_credentials_store":
			expected = "keyring"
		case "model_provider":
			expected = "openai"
		default:
			check = false
		}
		if check && strings.Trim(strings.TrimSpace(value), "\"'") != expected {
			return invalid("subscription profile conflicts with Codex config " + key + "; remove the conflicting provider override or use the default CLI account")
		}
	}
	return nil
}

// Rust eq_ignore_ascii_case folds only A-Z; Unicode folds such as long-s
// must not turn an active enterprise policy value into false.
func asciiFalse(value string) bool {
	if len(value) != 5 {
		return false
	}
	for i, want := range []byte("false") {
		got := value[i]
		if got >= 'A' && got <= 'Z' {
			got += 'a' - 'A'
		}
		if got != want {
			return false
		}
	}
	return true
}
