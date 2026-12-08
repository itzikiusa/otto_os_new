// Package awsenv preserves the shared otto-core AWS subprocess environment.
// It constructs values only and never logs or resolves credentials.
package awsenv

import "strings"

type StaticCreds struct {
	AccessKeyID     string
	SecretAccessKey string
	SessionToken    *string
}
type Mode uint8

const (
	Profile Mode = iota
	AccessKeys
)

type Auth struct {
	Mode        Mode
	Profile     *string
	Credentials *StaticCreds
}

// Build preserves source pair order and optional-value rules. Profile mode
// never emits a blank AWS_PROFILE, because AWS CLI treats it as a named profile.
func Build(auth Auth, region string, endpoint *string) [][2]string {
	env := [][2]string{{"AWS_REGION", region}, {"AWS_DEFAULT_REGION", region}, {"AWS_PAGER", ""}, {"AWS_CLI_AUTO_PROMPT", "off"}}
	if endpoint != nil {
		if value := strings.TrimSpace(*endpoint); value != "" {
			env = append(env, [2]string{"AWS_ENDPOINT_URL", value}, [2]string{"AWS_EC2_METADATA_DISABLED", "true"})
		}
	}
	if auth.Mode == AccessKeys {
		if c := auth.Credentials; c != nil {
			env = append(env, [2]string{"AWS_ACCESS_KEY_ID", c.AccessKeyID}, [2]string{"AWS_SECRET_ACCESS_KEY", c.SecretAccessKey})
			if c.SessionToken != nil && *c.SessionToken != "" {
				env = append(env, [2]string{"AWS_SESSION_TOKEN", *c.SessionToken})
			}
		}
	} else if auth.Profile != nil {
		if value := strings.TrimSpace(*auth.Profile); value != "" {
			env = append(env, [2]string{"AWS_PROFILE", value})
		}
	}
	return env
}

// ApplyInherited matches Command.env_remove("AWS_PROFILE") followed by ordered
// Command.envs. Other inherited credentials remain, exactly as source. Last
// overlay wins; caller slices are not changed. Output ordering is deterministic.
func ApplyInherited(base []string, overrides [][2]string) []string {
	out := make([]string, 0, len(base)+len(overrides))
	positions := map[string]int{}
	set := func(key, value string) {
		if i, ok := positions[key]; ok {
			out[i] = key + "=" + value
		} else {
			positions[key] = len(out)
			out = append(out, key+"="+value)
		}
	}
	for _, entry := range base {
		key, value, ok := strings.Cut(entry, "=")
		if !ok || key == "AWS_PROFILE" {
			continue
		}
		set(key, value)
	}
	for _, pair := range overrides {
		set(pair[0], pair[1])
	}
	return out
}
