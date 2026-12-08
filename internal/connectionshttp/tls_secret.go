package connectionshttp

import (
	"encoding/json"
	"otto/internal/connectionsrepo"
	"strings"
)

func tlsClientKeyRef(raw json.RawMessage) string {
	p, e := paramsMap(raw)
	if e != nil || p == nil {
		return ""
	}
	tls, ok := p["tls"].(map[string]any)
	if !ok {
		return ""
	}
	ref, _ := tls["client_key_ref"].(string)
	return strings.TrimSpace(ref)
}

func hasInlineTLSClientKey(raw json.RawMessage) bool {
	p, e := paramsMap(raw)
	if e != nil || p == nil {
		return false
	}
	switch tls := p["tls"].(type) {
	case map[string]any:
		s, ok := tls["client_key"].(string)
		return ok && strings.TrimSpace(s) != ""
	case []any:
		if len(tls) > 4 {
			s, ok := tls[4].(string)
			return ok && strings.TrimSpace(s) != ""
		}
	}
	return false
}

func tlsModeDisabled(tls map[string]any) bool {
	raw, ok := tls["mode"]
	if !ok || raw == nil {
		return false
	}
	switch v := raw.(type) {
	case string:
		return v == "disable" || v == "disabled"
	case map[string]any:
		if len(v) == 1 {
			if _, ok := v["disable"]; ok {
				return true
			}
			if _, ok := v["disabled"]; ok {
				return true
			}
		}
	}
	return false
}

func positionalTLSToMap(slice []any) map[string]any {
	names := []string{"mode", "verify", "ca_cert", "client_cert", "client_key", "server_name"}
	out := make(map[string]any, len(slice))
	for i := 0; i < len(slice) && i < len(names); i++ {
		if slice[i] != nil {
			out[names[i]] = slice[i]
		}
	}
	return out
}

// prepareTLSClientKeyUpdate extracts any incoming params.tls.client_key private
// key material, strips plaintext client_key and caller-supplied client_key_ref
// / has_client_key fields so SQLite never persists plaintext PEM or accepts
// forged SecretStore references, and determines whether an existing stored
// client_key_ref should be preserved or reclaimed.
func prepareTLSClientKeyUpdate(raw json.RawMessage, oldKeyRef string) (sanitized json.RawMessage, newKey *string, keepOld bool, clearOld bool) {
	p, e := paramsMap(raw)
	if e != nil || p == nil {
		return raw, nil, false, oldKeyRef != ""
	}
	tlsRaw, hasTLS := p["tls"]
	if !hasTLS || tlsRaw == nil {
		return raw, nil, false, oldKeyRef != ""
	}
	var tls map[string]any
	switch v := tlsRaw.(type) {
	case map[string]any:
		tls = v
	case []any:
		if len(v) <= 4 {
			return raw, nil, false, oldKeyRef != ""
		}
		s, ok := v[4].(string)
		if !ok || strings.TrimSpace(s) == "" {
			return raw, nil, false, oldKeyRef != ""
		}
		tls = positionalTLSToMap(v)
		p["tls"] = tls
	default:
		return raw, nil, false, oldKeyRef != ""
	}

	rawKeyVal, hasClientKey := tls["client_key"]
	incomingKey, _ := rawKeyVal.(string)
	clientCert, _ := tls["client_cert"].(string)
	hasFlagVal, hasFlagField := tls["has_client_key"]
	hasClientKeyFlag, _ := hasFlagVal.(bool)
	incomingRefVal, hasRefField := tls["client_key_ref"]
	incomingRef, _ := incomingRefVal.(string)

	// Fast no-op path: leave params byte-identical when no TLS client key
	// fields are present and nothing was previously stored.
	if !hasClientKey && !hasFlagField && !hasRefField && oldKeyRef == "" {
		return raw, nil, false, false
	}

	// Always strip plaintext client_key and caller-supplied ref/indicator first.
	delete(tls, "client_key")
	delete(tls, "client_key_ref")
	delete(tls, "has_client_key")

	if tlsModeDisabled(tls) {
		encoded, me := json.Marshal(p)
		if me != nil {
			return raw, nil, false, oldKeyRef != ""
		}
		return json.RawMessage(encoded), nil, false, oldKeyRef != ""
	}

	if hasClientKey {
		if strings.TrimSpace(incomingKey) != "" {
			encoded, me := json.Marshal(p)
			if me != nil {
				return raw, &incomingKey, false, oldKeyRef != ""
			}
			return json.RawMessage(encoded), &incomingKey, false, oldKeyRef != ""
		}
		// Explicit client_key: "" or client_key: null clears the stored key.
		encoded, me := json.Marshal(p)
		if me != nil {
			return raw, nil, false, oldKeyRef != ""
		}
		return json.RawMessage(encoded), nil, false, oldKeyRef != ""
	}

	// client_key omitted: preserve existing ref when mTLS stays active or the
	// caller echoed back the existing indicator/ref while updating other fields.
	if oldKeyRef != "" && (strings.TrimSpace(clientCert) != "" || hasClientKeyFlag || strings.TrimSpace(incomingRef) == oldKeyRef) {
		tls["client_key_ref"] = oldKeyRef
		tls["has_client_key"] = true
		encoded, me := json.Marshal(p)
		if me != nil {
			return raw, nil, true, false
		}
		return json.RawMessage(encoded), nil, true, false
	}

	encoded, me := json.Marshal(p)
	if me != nil {
		return raw, nil, false, oldKeyRef != ""
	}
	return json.RawMessage(encoded), nil, false, oldKeyRef != ""
}

func setTLSClientKeyRef(raw json.RawMessage, ref string) (json.RawMessage, error) {
	p, e := paramsMap(raw)
	if e != nil || p == nil {
		return raw, e
	}
	tls, ok := p["tls"].(map[string]any)
	if !ok {
		return raw, nil
	}
	delete(tls, "client_key")
	tls["client_key_ref"] = ref
	tls["has_client_key"] = true
	encoded, e := json.Marshal(p)
	if e != nil {
		return raw, e
	}
	return json.RawMessage(encoded), nil
}

// redactTLSClientKey provides defense-in-depth stripping of params.tls.client_key
// before any connection object is serialized in an HTTP response.
func redactTLSClientKey(c connectionsrepo.Connection) connectionsrepo.Connection {
	p, e := paramsMap(c.Params)
	if e != nil || p == nil {
		return c
	}
	switch tls := p["tls"].(type) {
	case map[string]any:
		if _, ok := tls["client_key"]; !ok {
			return c
		}
		delete(tls, "client_key")
		if encoded, me := json.Marshal(p); me == nil {
			c.Params = json.RawMessage(encoded)
		}
	case []any:
		if len(tls) <= 4 || tls[4] == nil {
			return c
		}
		tls[4] = nil
		if encoded, me := json.Marshal(p); me == nil {
			c.Params = json.RawMessage(encoded)
		}
	}
	return c
}
