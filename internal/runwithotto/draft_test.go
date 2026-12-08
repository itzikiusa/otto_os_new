package runwithotto

import "testing"

func TestSourceSavedDraftValidatesOptionalSessionID(t *testing.T) {
	for _, raw := range []string{`{"title":"T","description":"D","source_branch":"s","target_branch":"t","session_id":7}`, `{"title":"T","description":"D","source_branch":"s","target_branch":"t","session_id":"a","session_id":"b"}`} {
		if _, err := decodeDraft(raw); err == nil {
			t.Fatal("invalid source session_id accepted", raw)
		}
	}
	for _, raw := range []string{`{"title":"T","description":"D","source_branch":"s","target_branch":"t","session_id":null}`, `{"title":"T","description":"D","source_branch":"s","target_branch":"t","session_id":"owned-session"}`} {
		if _, err := decodeDraft(raw); err != nil {
			t.Fatal(err)
		}
	}
}
