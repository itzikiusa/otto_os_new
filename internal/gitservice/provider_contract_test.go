package gitservice

import (
	"encoding/json"
	"otto/internal/core"
	"strings"
	"testing"
)

func TestProviderHeadPinReachabilityAndFlattenedJSON(t *testing.T) {
	for _, test := range []struct {
		actual, expected string
		ok               bool
	}{{"ABCDEF012345", "abcdef0", true}, {"abcdef0", "ABCDEF012345", true}, {"abcdef", "abcdef", false}, {"", "abcdef012345", false}, {"different", "abcdef0", false}} {
		actual := test.actual
		err := CheckPRHead(&actual, test.expected)
		if test.ok && err != nil {
			t.Fatal(err)
		}
		if !test.ok {
			errorKind(t, err, core.Conflict)
		}
	}
	base := "https://gitlab.corp.example/api/v4"
	if err := CheckProviderRemoteReachable("gitlab", "git@gitlab.corp.example:group/repo.git", &base); err != nil {
		t.Fatal(err)
	}
	errorKind(t, CheckProviderRemoteReachable("gitlab", "git@gitlab.corp.example:group/repo.git", nil), core.Invalid)
	errorKind(t, CheckProviderRemoteReachable("github", "git@github.corp.example:owner/repo.git", nil), core.Invalid)
	detail := PrDetail{PrSummary: PrSummary{Number: 7, Title: "title"}, DescriptionMD: "description"}
	raw, err := json.Marshal(detail)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"number":7`, `"description_md":"description"`, `"comments":[]`, `"labels":[]`, `"reviewers":[]`} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("missing %s: %s", want, raw)
		}
	}
	if strings.Contains(string(raw), `"summary"`) {
		t.Fatal(string(raw))
	}
}
