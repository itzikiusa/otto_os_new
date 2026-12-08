package workflows

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSourceGitAdmissionSeedsOnlyMissingFieldsAndPreservesDeclarations(t *testing.T) {
	entries := []RepoEntry{{Repo: "bad", Error: strPtr("missing")}, {Repo: "good", RepoID: strPtr("R"), Worktree: strPtr("/owned"), Base: strPtr("develop")}}
	got := SeedInputFromEntries(json.RawMessage(`{"working_directory":" /chosen ","base":null,"repo_id":"","repos":[{"repo":"original"}]}`), entries)
	m := bindingFields(got)
	if string(m["working_directory"]) != `" /chosen "` || string(m["base"]) != `"develop"` || string(m["repo_id"]) != `"R"` || string(m["repos"]) != `[{"repo_id":"R","worktree":"/owned","base":"develop"}]` {
		t.Fatal(string(got))
	}
	if entries[0].Error == nil || entries[1].Repo != "good" {
		t.Fatal(entries)
	}
	scalar := SeedInputFromEntries(json.RawMessage(`42`), entries)
	if !strings.Contains(string(scalar), `"input":42`) {
		t.Fatal(string(scalar))
	}
	if got := SeedInputFromEntries(json.RawMessage(`null`), entries); strings.Contains(string(got), `"input"`) {
		t.Fatal(string(got))
	}
	if got := SeedInputFromEntries(json.RawMessage(`42`), entries[:1]); string(got) != "42" {
		t.Fatal(string(got))
	}
}
func TestSourceGitAdmissionFetchableBaseNames(t *testing.T) {
	for _, v := range []string{"develop", "hotfix/ABC-7", "üñicode"} {
		if !FetchableWorkflowBranch(v) {
			t.Fatal(v)
		}
	}
	for _, v := range []string{"", "-main", "/main", "a..b", "a:b", "a^b", "a~b", "a?b", "a*b", "a[b", "a\\b", "a+b", "a b", "a\x00b", "a\u2003b"} {
		if FetchableWorkflowBranch(v) {
			t.Fatal(v)
		}
	}
}
