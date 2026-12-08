package issues

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSourceAccountRequestRequiredFieldsAndTriStateExpiry(t *testing.T) {
	var create CreateIssueAccountReq
	if e := json.Unmarshal([]byte(`["linear","Label","","","key"]`), &create); e != nil || create.Provider != Linear || create.Token != "key" {
		t.Fatal(create, e)
	}
	for _, raw := range []string{`{"provider":"linear","label":"L","token":"key"}`, `["linear","L"]`, `{"provider":"jira","label":"L","email":"e","base_url":"u","token":"t","token":"other"}`} {
		if e := json.Unmarshal([]byte(raw), &create); e == nil {
			t.Fatal("required/duplicate source fields accepted", raw)
		}
	}
	var update UpdateIssueAccountReq
	if e := json.Unmarshal([]byte(`{}`), &update); e != nil || update.TokenExpiresAt != nil {
		t.Fatal(update, e)
	}
	if e := json.Unmarshal([]byte(`{"token_expires_at":null}`), &update); e != nil || update.TokenExpiresAt == nil || *update.TokenExpiresAt != nil {
		t.Fatal("explicit null expiry was lost", update, e)
	}
	encoded, e := json.Marshal(update)
	if e != nil || !strings.Contains(string(encoded), `"token_expires_at":null`) {
		t.Fatal(string(encoded), e)
	}
	if e := json.Unmarshal([]byte(`{"token_expires_at":"2016-12-31 23:59:60.000001+00:00"}`), &update); e != nil || update.TokenExpiresAt == nil || *update.TokenExpiresAt == nil {
		t.Fatal(update, e)
	}
	if _, e = json.Marshal(update); e != nil {
		t.Fatal(e)
	}
	if e := json.Unmarshal([]byte(`[null,null,null,null]`), &update); e != nil || update.TokenExpiresAt != nil {
		t.Fatal("source expiry serde(default) missing sequence tail", update, e)
	}
	if e := json.Unmarshal([]byte(`[]`), &update); e == nil {
		t.Fatal("nondefault Option sequence slots omitted")
	}
}
