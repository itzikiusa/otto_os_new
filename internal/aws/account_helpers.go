package aws

import (
	"strings"
	"unicode"

	"otto/internal/core"
	"otto/internal/netguard"
)

func ValidateEndpointURL(raw string) (string, error) {
	s := strings.TrimRight(strings.TrimSpace(raw), "/")
	invalid := func(s string) (string, error) { return "", core.Error{Kind: core.Invalid, Detail: s} }
	if len(s) > 512 {
		return invalid("endpoint_url is too long (max 512)")
	}
	for _, c := range s {
		if unicode.IsSpace(c) || unicode.IsControl(c) {
			return invalid("endpoint_url must not contain whitespace")
		}
	}
	lower := strings.ToLower(s)
	if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		return invalid("endpoint_url must be an http:// or https:// URL (e.g. http://localhost:4566)")
	}
	if e := netguard.RequireTLSOrLoopback(s); e != nil {
		return invalid("endpoint_url: " + e.Error())
	}
	return s, nil
}
func text(v any, key string) (string, bool) {
	m, ok := v.(map[string]any)
	if !ok {
		return "", false
	}
	s, ok := m[key].(string)
	return s, ok
}
func ParseIdentity(v any) *Identity {
	account, ok := text(v, "Account")
	if !ok {
		return nil
	}
	arn, ok := text(v, "Arn")
	if !ok {
		return nil
	}
	user, _ := text(v, "UserId")
	return &Identity{Account: account, ARN: arn, UserID: user}
}
func ParseAssumed(v any) *StaticCreds {
	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	access, ok := text(m["Credentials"], "AccessKeyId")
	if !ok {
		return nil
	}
	secret, ok := text(m["Credentials"], "SecretAccessKey")
	if !ok {
		return nil
	}
	c := &StaticCreds{AccessKeyID: access, SecretAccessKey: secret}
	if token, ok := text(m["Credentials"], "SessionToken"); ok {
		c.SessionToken = &token
	}
	return c
}
func WithJSONOutput(args []string) []string {
	out := append([]string{}, args...)
	if len(args) > 0 && args[0] == "s3" {
		return out
	}
	for _, a := range args {
		if a == "--output" {
			return out
		}
	}
	return append(out, "--output", "json")
}
func ClassifyProbe(out CLIOutput, e error) (PermState, bool) {
	if e != nil {
		return Unknown, false
	}
	if out.OK() {
		return Allowed, false
	}
	switch ClassifyStderr(out.Stderr) {
	case LoginRequired:
		return Unknown, true
	case AccessDenied:
		return Denied, false
	}
	return Unknown, false
}
