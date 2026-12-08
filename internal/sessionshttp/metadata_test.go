package sessionshttp

import (
	"encoding/json"
	"testing"

	"otto/internal/auth"
)

func TestProtectedMetadataUsesSourceValueNumberEquality(t *testing.T) {
	for _, tc := range []struct {
		old, patch string
		allowed    bool
	}{
		{`{"client_id":1.0}`, `{"client_id":1e0}`, true},
		{`{"client_id":-0.0}`, `{"client_id":0e5}`, true},
		{`{"client_id":0}`, `{"client_id":-0}`, false},
		{`{"client_id":1}`, `{"client_id":1.0}`, false},
		{`{"client_id":{"array":[1.0,18446744073709551615]}}`, `{"client_id":{"array":[1e0,18446744073709551615]}}`, true},
	} {
		got, e := protectedPatch(auth.Context{}, json.RawMessage(tc.old), json.RawMessage(tc.patch))
		if (e == nil) != tc.allowed {
			t.Fatalf("old=%s patch=%s allowed=%v got=%s err=%v", tc.old, tc.patch, tc.allowed, got, e)
		}
	}
}
