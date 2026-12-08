package profiles

import (
	"otto/internal/orderedjson"
	"reflect"
	"strings"
	"testing"
)

func def(id string, groups ...string) Definition {
	return Definition{ID: id, Name: strings.ToUpper(id), Groups: groups}
}
func full() Definition { return Definition{ID: "full", Name: "Full", AllTools: true} }
func TestCanonicalSourceNamesAndGroupMembership(t *testing.T) {
	for _, n := range []string{"otto.create_pr", "otto_create_pr", "create_pr"} {
		if Canonical(n) != "create_pr" || GroupOf(n) == nil || GroupOf(n).ID != "git" {
			t.Fatal(n)
		}
	}
	for tool, want := range map[string]string{"k8s_logs": "kubernetes", "otto_db_query": "database", "otto_ui_request_control": "ui", "mcp__github__list_issues": "external"} {
		g := GroupOf(tool)
		if g == nil || g.ID != want {
			t.Fatalf("tool=%s group=%+v", tool, g)
		}
	}
	if GroupOf("no_such_tool") != nil {
		t.Fatal("unknown tool grouped")
	}
	seen := map[string]bool{}
	for _, g := range Groups() {
		if seen[g.ID] {
			t.Fatal("duplicate group", g.ID)
		}
		seen[g.ID] = true
		for _, tool := range g.Exact {
			hits := []string{}
			for _, candidate := range Groups() {
				if candidate.Contains(tool) {
					hits = append(hits, candidate.ID)
				}
			}
			if !reflect.DeepEqual(hits, []string{g.ID}) {
				t.Fatalf("tool %s multiple owners %v", tool, hits)
			}
		}
	}
	if len(seen) != 21 {
		t.Fatalf("source group count=%d", len(seen))
	}
}
func TestProfileSourceIncludesExcludesAndUnion(t *testing.T) {
	db := def("database", "database")
	for _, tool := range []string{"otto.query_db_readonly", "otto_db_query", "otto_db_schema", "list_connections"} {
		if !db.Allows(tool) {
			t.Fatal(tool)
		}
	}
	for _, tool := range []string{"otto.create_pr", "k8s_logs", "otto_search_issues", "mcp__x__y"} {
		if db.Allows(tool) {
			t.Fatal(tool)
		}
	}
	tuned := db
	tuned.IncludeTools = []string{"list_workspaces"}
	tuned.ExcludeTools = []string{"db_query"}
	if !tuned.Allows("otto_list_workspaces") || tuned.Allows("otto_db_query") || !tuned.Allows("otto_db_schema") {
		t.Fatal("include/exclude semantics")
	}
	most := full()
	most.ExcludeTools = []string{"merge_pr"}
	if most.IsFull() || !most.Allows("otto.create_pr") || most.Allows("otto.merge_pr") {
		t.Fatal("Full exclusions")
	}
	filter := NewFilter([]Definition{db, def("issues", "issues", "confluence")})
	if filter.Label != "DATABASE + ISSUES" || !reflect.DeepEqual(filter.IDs, []string{"database", "issues"}) || !filter.Allows("otto_db_query") || !filter.Allows("otto.get_confluence_page") || filter.Allows("otto.create_pr") {
		t.Fatal(filter)
	}
	list := []any{map[string]any{"name": "otto_db_query"}, map[string]any{"name": "otto_create_pr"}, map[string]any{"name": "otto_search_issues"}, map[string]any{"name": "k8s_logs"}, map[string]any{}, nil}
	got := filter.RetainListed(list)
	if len(got) != 2 || got[0].(map[string]any)["name"] != "otto_db_query" || got[1].(map[string]any)["name"] != "otto_search_issues" {
		t.Fatal(got)
	}
	withFull := NewFilter([]Definition{db, full()})
	if !withFull.IsUnrestricted() || !withFull.Allows("anything_at_all") || !NewFilter(nil).Allows("otto.merge_pr") {
		t.Fatal("empty/full tightened")
	}
	// Exclusion is per-profile: another profile may include the same tool.
	if !NewFilter([]Definition{most, def("git", "git")}).Allows("merge_pr") {
		t.Fatal("profile union became global deny")
	}
	if msg := filter.Denial("otto_create_pr"); !strings.Contains(msg, "otto_create_pr") || !strings.Contains(msg, `"DATABASE + ISSUES"`) {
		t.Fatal(msg)
	}
}
func TestNormalizeSourceFieldsAndParseIDs(t *testing.T) {
	g, i, e, err := NormalizeFields([]string{"git", "git"}, []string{"otto.list_workspaces"}, []string{"otto_merge_pr"})
	if err != nil || !reflect.DeepEqual(g, []string{"git"}) || !reflect.DeepEqual(i, []string{"list_workspaces"}) || !reflect.DeepEqual(e, []string{"merge_pr"}) {
		t.Fatal(g, i, e, err)
	}
	if _, _, _, err := NormalizeFields([]string{"nope"}, nil, nil); err == nil {
		t.Fatal("unknown group")
	}
	if _, _, _, err := NormalizeFields(nil, []string{"typo_tool"}, nil); err == nil {
		t.Fatal("unknown tool")
	}
	if !reflect.DeepEqual(ParseIDs(" database, ,issues "), []string{"database", "issues"}) || len(ParseIDs(strings.Repeat("db,", 30))) != 16 {
		t.Fatal("profile IDs parsing")
	}
	for _, p := range Presets() {
		for _, id := range p.Groups {
			if Group(id) == nil {
				t.Fatalf("preset%v unknown group%s", p, id)
			}
		}
	}
	if len(Presets()) != 5 || Presets()[0].ID != "full" || !Presets()[0].AllTools {
		t.Fatal("source presets lost")
	}
}

func TestRetainListedActualRuntimeOrderedShapeAndExistingMaps(t *testing.T) {
	filter := NewFilter([]Definition{def("database", "database")})
	first := orderedjson.New()
	first.Set("name", "otto.query_db_readonly")
	first.Set("inputSchema", orderedjson.New())
	hidden := orderedjson.New()
	hidden.Set("name", "otto.create_pr")
	last := map[string]any{"name": "otto_db_schema"}
	malformed := orderedjson.New()
	malformed.Set("name", 7)
	got := filter.RetainListed([]any{first, hidden, malformed, nil, map[string]any{}, last})
	if len(got) != 2 || got[0] != first {
		t.Fatalf("actual runtime shape lost: %#v", got)
	}
	if reflect.ValueOf(got[1]).Pointer() != reflect.ValueOf(last).Pointer() {
		t.Fatal("map copied or order changed")
	}
}
