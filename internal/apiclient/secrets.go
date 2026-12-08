package apiclient

import (
	"fmt"
	"strings"
)

const SecretMask = "***"

func RequestSecretRef(id string) string     { return "otto.api.request." + id }
func EnvironmentSecretRef(id string) string { return "otto.api.env." + id }
func secretMembers(kind string) []string {
	switch kind {
	case "bearer":
		return []string{"token"}
	case "basic":
		return []string{"password"}
	case "api_key":
		return []string{"value"}
	case "oauth2":
		return []string{"client_secret", "refresh_token", "password", "access_token"}
	}
	return nil
}
func MarkerRef(v any) (string, bool) {
	m, ok := v.(map[string]any)
	if !ok || len(m) != 1 {
		return "", false
	}
	s, ok := m["$secret"].(string)
	return s, ok
}
func cloneObject(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// SplitAuthSecrets never writes the caller's map or follows a grafted marker.
func SplitAuthSecrets(auth any, own string, existing map[string]string) (any, map[string]string, error) {
	m, ok := auth.(map[string]any)
	blob := map[string]string{}
	if !ok {
		return auth, blob, nil
	}
	out := cloneObject(m)
	for _, member := range secretMembers(stringField(m, "type", "none")) {
		v := m[member]
		if text, ok := v.(string); ok && text != "" {
			blob[member] = text
			out[member] = map[string]any{"$secret": own}
		} else if ref, ok := MarkerRef(v); ok {
			if ref != own {
				return nil, nil, fmt.Errorf("auth member '%s' references a foreign secret ref", member)
			}
			if old, ok := existing[member]; ok {
				blob[member] = old
			} else {
				out[member] = ""
			}
		}
	}
	return out, blob, nil
}
func RedactAuth(auth any) any {
	m, ok := auth.(map[string]any)
	if !ok {
		return auth
	}
	out := cloneObject(m)
	for _, member := range secretMembers(stringField(m, "type", "none")) {
		text, nonempty := m[member].(string)
		_, marked := MarkerRef(m[member])
		if nonempty && text != "" || marked {
			out[member] = SecretMask
		}
	}
	return out
}
func ScrubString(input string, values []string) string {
	for _, value := range values {
		if len(value) >= 4 {
			input = strings.ReplaceAll(input, value, SecretMask)
		}
	}
	return input
}

// IsSensitiveHeader reports whether a header name matches Otto's shared
// credential-header policy (history masking's secretShaped predicate plus
// cookie/set-cookie and redirect-sensitive cookie2/www-authenticate;
// proxy-authorization is matched via secretShaped's "authorization").
func IsSensitiveHeader(name string) bool {
	k := strings.ToLower(strings.TrimSpace(name))
	if k == "" {
		return false
	}
	return secretShaped(k) || k == "cookie" || k == "cookie2" || k == "set-cookie" || k == "www-authenticate"
}
