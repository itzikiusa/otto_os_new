package issues

import (
	"encoding/json"
	"strings"
	"testing"
)

const sourceConfluenceSent = `<h2>T</h2><table><tbody><tr><th><p>a</p></th><th><p>b</p></th></tr><tr><td><p>1</p></td><td><p>2</p></td></tr></tbody></table><ac:structured-macro ac:name="code"><ac:parameter ac:name="language">sql</ac:parameter><ac:plain-text-body><![CDATA[select 1]]></ac:plain-text-body></ac:structured-macro>`

func confluenceExpect() PageExpect {
	space, parent := "ENG", "42"
	return PageExpect{Title: "Plan", SpaceKey: &space, ParentID: &parent, Version: 3, Storage: sourceConfluenceSent}
}
func confluencePageFixture(storage string) map[string]any {
	return map[string]any{"title": "Plan", "space": map[string]any{"key": "ENG"}, "version": map[string]any{"number": json.Number("3")}, "ancestors": []any{map[string]any{"id": "1"}, map[string]any{"id": "42"}}, "body": map[string]any{"storage": map[string]any{"value": storage}}}
}
func TestSourceConfluenceFaithfulPageEveryCheck(t *testing.T) {
	stored := strings.ReplaceAll(strings.ReplaceAll(sourceConfluenceSent, "<table>", `<table data-layout="default">`), `ac:name="code"`, `ac:name="code" ac:schema-version="1" ac:macro-id="x"`)
	checks := comparePage(confluenceExpect(), confluencePageFixture(stored))
	var names []string
	for _, c := range checks {
		names = append(names, c.Name)
		if !c.OK {
			t.Error(c)
		}
	}
	if strings.Join(names, ",") != "title,space,parent,version,body_structure,body_text" {
		t.Fatal(names)
	}
}
func TestSourceConfluencePageMismatchesBothSides(t *testing.T) {
	stored := strings.ReplaceAll(strings.ReplaceAll(sourceConfluenceSent, "<tr><td><p>1</p></td><td><p>2</p></td></tr>", ""), ">sql<", ">text<")
	body := confluencePageFixture(stored)
	body["version"] = map[string]any{"number": json.Number("2")}
	body["ancestors"] = []any{}
	v := VerificationFromChecks(comparePage(confluenceExpect(), body))
	if v.OK {
		t.Fatal(v)
	}
	bad := []VerificationCheck{}
	for _, c := range v.Checks {
		if !c.OK {
			bad = append(bad, c)
		}
	}
	if len(bad) != 4 || bad[0].Name != "parent" || bad[0].Detail != "expected 42, got (none)" || bad[1].Name != "version" || bad[1].Detail != "expected 3, got 2" || bad[2].Name != "body_structure" || !strings.Contains(bad[2].Detail, "sent table[2x2,header], stored table[1x2,header]") || bad[3].Name != "body_text" {
		t.Fatal(bad)
	}
}
func TestSourceConfluenceCommentContainer(t *testing.T) {
	body := map[string]any{"container": map[string]any{"id": "7"}, "body": map[string]any{"storage": map[string]any{"value": "<p>hi</p>"}}}
	for _, c := range compareComment("7", "<p>hi</p>", body) {
		if !c.OK {
			t.Error(c)
		}
	}
	c := compareComment("8", "<p>hi</p>", body)
	if c[0].OK || c[0].Detail != "expected page 8, got 7" {
		t.Fatal(c)
	}
}
