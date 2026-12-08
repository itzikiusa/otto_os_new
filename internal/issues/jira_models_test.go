package issues

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestJiraPublicModelsSerdeAndPositional(t *testing.T) {
	var user JiraUser
	if e := json.Unmarshal([]byte(`["id","Name",null]`), &user); e != nil || user.AccountID != "id" || user.DisplayName != "Name" || user.AvatarURL != nil {
		t.Fatal(user, e)
	}
	if e := json.Unmarshal([]byte(`["id","Name"]`), &user); e == nil {
		t.Fatal("source Option slot omitted")
	}
	var dev DevStatus
	for _, s := range []string{`{"branches":null,"commits":[],"pull_requests":[]}`, `{"branches":[],"commits":[],"pull_requests":[],"commits":[]}`} {
		if e := json.Unmarshal([]byte(s), &dev); e == nil {
			t.Fatal(s)
		}
	}
	raw, e := json.Marshal(DevStatus{})
	if e != nil || string(raw) != `{"branches":[],"commits":[],"pull_requests":[]}` {
		t.Fatal(string(raw), e)
	}
	var summary IssueSummary
	if e := json.Unmarshal([]byte(`["P-1","s","Open","Task","url"]`), &summary); e != nil || summary.Key != "P-1" {
		t.Fatal(summary, e)
	}
	raw, _ = json.Marshal(summary)
	if strings.Contains(string(raw), "parent_key") || strings.Contains(string(raw), "fix_versions") {
		t.Fatal(string(raw))
	}
	var full IssueFull
	if e := json.Unmarshal([]byte(`{}`), &full); e == nil {
		t.Fatal("missing source required fields")
	}
}
