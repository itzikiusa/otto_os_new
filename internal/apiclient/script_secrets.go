package apiclient

import (
	"fmt"
	"otto/internal/apiclient/scripts"
	"reflect"
	"sort"
	"strings"
)

// ScriptSecrets keeps Keychain environment secret values out of pre/post scripts:
// scripts see {{KEY}} placeholders, cannot compute with secret values, and untouched
// placeholders are restored to their authorized Keychain values before merge.
type ScriptSecrets struct {
	values map[string]string
}

func newScriptSecrets(vars map[string]any, envBlob map[string]string, secretKeys []string) ScriptSecrets {
	values := map[string]string{}
	for _, key := range secretKeys {
		secret, ok := envBlob[key]
		if !ok {
			continue
		}
		if current, isStr := vars[key].(string); isStr && current == secret {
			values[key] = secret
		}
	}
	return ScriptSecrets{values: values}
}

func scriptSecretPlaceholder(key string) string {
	return "{{" + key + "}}"
}

func (s ScriptSecrets) scriptVars(vars map[string]any) map[string]string {
	out := scriptVars(vars)
	for key := range s.values {
		out[key] = scriptSecretPlaceholder(key)
	}
	return out
}

func (s ScriptSecrets) restore(outVars map[string]string) {
	if outVars == nil {
		return
	}
	for key, value := range s.values {
		if current, ok := outVars[key]; ok && current == scriptSecretPlaceholder(key) {
			outVars[key] = value
		}
	}
}

func (s ScriptSecrets) checkPre(code string, before scripts.Request, out scripts.Outcome) error {
	if out.Request == nil || len(s.values) == 0 {
		return nil
	}
	after := out.Request
	changed := after.Method != before.Method ||
		after.URL != before.URL ||
		!reflect.DeepEqual(decodeValue(string(after.Headers)), decodeValue(string(before.Headers))) ||
		after.Body != before.Body
	if !changed {
		return nil
	}
	sent := jsonText([]any{after.URL, decodeValue(string(after.Headers)), after.Body})
	keys := make([]string, 0, len(s.values))
	for key := range s.values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		placeholder := scriptSecretPlaceholder(key)
		if !scriptNamesKey(code, key) || strings.Contains(sent, placeholder) {
			continue
		}
		carriedInVar := false
		for name, val := range out.Vars {
			if name != key && strings.Contains(val, placeholder) {
				carriedInVar = true
				break
			}
		}
		if carriedInVar {
			continue
		}
		return fmt.Errorf("the pre-request script computes with secret '%s', but scripts only see the placeholder %s, never the value — the request would carry a wrong credential. Put %s in the request itself (signing with a stored secret is not supported in saved or automated runs)", key, placeholder, placeholder)
	}
	return nil
}

func scriptNamesKey(code, key string) bool {
	for _, quote := range []string{"'", `"`, "`"} {
		if strings.Contains(code, quote+key+quote) {
			return true
		}
	}
	return false
}
