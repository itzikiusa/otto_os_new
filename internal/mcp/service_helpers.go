package mcp

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"sort"
	"time"
)

func EnvKeyError(keys []string) string {
	for _, key := range keys {
		valid := len(key) > 0
		for i, c := range []byte(key) {
			if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c == '_' || i > 0 && c >= '0' && c <= '9') {
				valid = false
				break
			}
		}
		if !valid {
			return "env key " + rustDebugString(key) + " must be a shell variable name: letters, digits and '_', not starting with a digit"
		}
	}
	return ""
}

type SweepAction uint8

const (
	SweepSkip SweepAction = iota
	SweepProbe
	SweepPingLive
)

func SweepFor(live bool, ago *time.Duration) SweepAction {
	if ago == nil || *ago >= 6*time.Hour {
		return SweepSkip
	}
	if live {
		return SweepPingLive
	}
	return SweepProbe
}

// CapRows limits each visited result array. Arrays inside discarded elements
// do not affect maxSeen: this mirrors source take(MAX_ROWS) before recursion.
func CapRows(value any) (any, int) { maxSeen := 0; return capRows(value, &maxSeen), maxSeen }
func capRows(value any, maxSeen *int) any {
	switch v := value.(type) {
	case []any:
		n := len(v)
		if n > *maxSeen {
			*maxSeen = n
		}
		kept := min(n, 500)
		out := make([]any, 0, kept+1)
		for _, item := range v[:kept] {
			out = append(out, capRows(item, maxSeen))
		}
		if n > 500 {
			out = append(out, fmt.Sprintf("[otto: truncated — %d items, showing first 500]", n))
		}
		return out
	case *orderedjson.Object:
		out := orderedjson.New()
		v.Range(func(k string, item any) bool { out.Set(k, capRows(item, maxSeen)); return true })
		return out
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, item := range v {
			out[k] = capRows(item, maxSeen)
		}
		return out
	default:
		return value
	}
}
func ClientConfigHash(server ServerDetail, secretEnv, secretHeaders map[string]string) string {
	h := sha256.New()
	put := func(tag, value string) {
		h.Write([]byte(tag))
		var size [8]byte
		binary.LittleEndian.PutUint64(size[:], uint64(len(value)))
		h.Write(size[:])
		h.Write([]byte(value))
	}
	put("transport", server.Transport)
	put("command", server.Command)
	for _, arg := range server.Args {
		put("arg", arg)
	}
	url := ""
	if server.URL != nil {
		url = *server.URL
	}
	put("url", url)
	pairs := func(values map[string]string, keyTag, valueTag string) {
		keys := make([]string, 0, len(values))
		for key := range values {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			put(keyTag, key)
			put(valueTag, values[key])
		}
	}
	pairs(server.Env, "env.k", "env.v")
	pairs(server.Headers, "hdr.k", "hdr.v")
	pairs(secretEnv, "senv.k", "senv.v")
	pairs(secretHeaders, "shdr.k", "shdr.v")
	return hex.EncodeToString(h.Sum(nil))
}

type SecretReader interface {
	Get(string) (string, bool, error)
}

// ResolveSecrets preserves the governed client's stricter source contract,
// distinct from the legacy native-launcher provider's declared-key overlay.
// Store errors are intentionally replaced with the source conflict diagnostic.
func ResolveSecrets(server ServerDetail, store SecretReader) (map[string]string, map[string]string, error) {
	fail := func(message string) (map[string]string, map[string]string, error) {
		return nil, nil, core.Error{Kind: core.Conflict, Detail: message}
	}
	if !server.HasSecret {
		if len(server.SecretEnvKeys) > 0 || len(server.SecretHeaderKeys) > 0 {
			return fail("MCP credentials were not saved. Save the server credentials again.")
		}
		return map[string]string{}, map[string]string{}, nil
	}
	if store == nil {
		return fail("MCP credentials are unavailable. Unlock the secret store and retry.")
	}
	raw, found, err := store.Get("mcp-" + server.ID)
	if err != nil {
		return fail("MCP credentials are unavailable. Unlock the secret store and retry.")
	}
	if !found {
		return fail("MCP credentials are missing. Save the server credentials again.")
	}
	env, headers, err := parseSavedSecrets([]byte(raw))
	if err != nil {
		return fail("Saved MCP credentials are invalid. Save the server credentials again.")
	}
	for _, key := range server.SecretEnvKeys {
		if _, ok := env[key]; !ok {
			return fail("Saved MCP credentials are incomplete. Save the server credentials again.")
		}
	}
	for _, key := range server.SecretHeaderKeys {
		if _, ok := headers[key]; !ok {
			return fail("Saved MCP credentials are incomplete. Save the server credentials again.")
		}
	}
	return env, headers, nil
}
func parseSavedSecrets(raw []byte) (map[string]string, map[string]string, error) {
	if _, err := serdejson.ParseValue(raw); err != nil {
		return nil, nil, err
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	token, err := d.Token()
	if err != nil || token != json.Delim('{') {
		return nil, nil, fmt.Errorf("expected object")
	}
	env, headers := map[string]string{}, map[string]string{}
	seen := map[string]bool{}
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return nil, nil, err
		}
		var value json.RawMessage
		if err = d.Decode(&value); err != nil {
			return nil, nil, err
		}
		name := key.(string)
		if name != "env" && name != "headers" {
			continue
		}
		if seen[name] {
			return nil, nil, fmt.Errorf("duplicate field")
		}
		seen[name] = true
		fields, err := serdejson.ParseStringMap(value)
		if err != nil || fields == nil {
			return nil, nil, fmt.Errorf("expected string map")
		}
		if name == "env" {
			env = fields
		} else {
			headers = fields
		}
	}
	return env, headers, nil
}
