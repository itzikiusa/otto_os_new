package handoverhttp

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHandoverSourceRequestDefaultsPositionalAndExactFields(t *testing.T) {
	for _, raw := range []string{`{"target":{"kind":"existing_session","session_id":"target","Session_id":"wrong"},"focus":"actual","Focus":"wrong"}`, `[{"kind":"existing_session","session_id":"target"},"actual"]`, `[["existing_session","target"],"actual"]`} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/", strings.NewReader(raw))
		r.Header.Set("Content-Type", "application/json")
		v, ok := decodeBegin(w, r)
		if !ok || v.Target.Kind != "existing_session" || v.Target.SessionID != "target" || v.Focus == nil || *v.Focus != "actual" || v.IncludeGit != nil || v.Fast != nil || v.ArchiveSource != nil {
			t.Fatal(raw, w.Code, w.Body.String(), v)
		}
	}
}
func TestHandoverSourceTargetRejectsMissingDuplicateAndUnknownKind(t *testing.T) {
	for _, raw := range []string{`{"target":{"kind":"existing_session"}}`, `{"target":{"kind":"existing_session","session_id":"a","session_id":"b"}}`, `{"target":{"kind":"shell","provider":"shell"}}`, `{"target":{"kind":"new_agent","provider":null}}`} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/", strings.NewReader(raw))
		r.Header.Set("Content-Type", "application/json")
		if _, ok := decodeBegin(w, r); ok || w.Code != 422 {
			t.Fatal(raw, w.Code, w.Body.String())
		}
	}
}
