package memory

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestSourceGovernanceMergeSplitImport(t *testing.T) {
	s, db := memoryFixture(t)
	ctx := context.Background()
	in := DefaultNewMemory()
	in.Scope = Workspace
	in.Kind = "fact"
	in.SourceKind = "manual"
	in.Body = "First source"
	first, e := s.Save(ctx, "ws", "u", []NewMemory{in})
	if e != nil {
		t.Fatal(e)
	}
	in.Body = "Second source"
	second, e := s.Save(ctx, "ws", "u", []NewMemory{in})
	if e != nil {
		t.Fatal(e)
	}
	merged, e := s.Merge(ctx, "ws", "u", MergeRequest{IDs: []string{first[0].ID, first[0].ID, second[0].ID}, Title: "keeps self", Body: " first  SOURCE "})
	if e != nil || merged.ID != first[0].ID || !merged.Active || merged.State != "accepted" {
		t.Fatal(merged, e)
	}
	old, e := s.Get(ctx, "ws", second[0].ID)
	if e != nil || old.Active || old.State != "contradicted" || old.SupersededBy == nil || *old.SupersededBy != merged.ID {
		t.Fatal(old, e)
	}
	if _, e = s.Merge(ctx, "ws", "u", MergeRequest{IDs: []string{merged.ID, merged.ID}}); e == nil {
		t.Fatal("duplicate id counts twice")
	}
	for _, parts := range [][]SplitPart{{{Title: "same", Body: "FIRST source"}, {Title: "different", Body: "new"}}, {{Title: "a", Body: "NEW"}, {Title: "b", Body: " new "}}} {
		if _, e = s.Split(ctx, "ws", "u", merged.ID, SplitRequest{Parts: parts}); e == nil {
			t.Fatal("self or duplicate split accepted")
		}
	}
	split, e := s.Split(ctx, "ws", "u", merged.ID, SplitRequest{Parts: []SplitPart{{Title: "one", Body: "child one"}, {Title: "two", Body: "child two"}}})
	if e != nil || len(split.Memories) != 2 {
		t.Fatal(split, e)
	}
	parent, e := s.Get(ctx, "ws", merged.ID)
	if e != nil || parent.Active || parent.SupersededBy == nil || *parent.SupersededBy != split.Memories[0].ID {
		t.Fatal(parent, e)
	}
	for _, m := range split.Memories {
		if m.ProvenanceJSON == nil || !strings.Contains(*m.ProvenanceJSON, merged.ID) {
			t.Fatal(m)
		}
	}
	req := ImportRequest{Kind: "agents-md", Content: "# Policies\n\nPreamble.\n## A\n\nUse tests.\n## B\n\nKeep docs."}
	imp, e := s.ImportGoverned(ctx, "ws", "u", req)
	if e != nil || imp.Imported != 3 {
		t.Fatal(imp, e)
	}
	var idsJSON string
	if e = db.Reader.QueryRow(`SELECT memory_ids_json FROM governed_imports WHERE id=?`, imp.ImportID).Scan(&idsJSON); e != nil {
		t.Fatal(e)
	}
	var ids []string
	json.Unmarshal([]byte(idsJSON), &ids)
	for _, id := range ids {
		m, e := s.SetState(ctx, "ws", id, "accepted")
		if e != nil || m.ProvenanceJSON == nil {
			t.Fatal(m, e)
		}
	}
	repeated, e := s.ImportGoverned(ctx, "ws", "u", req)
	if e != nil || repeated.Imported != 0 {
		t.Fatal(repeated, e)
	}
	for _, id := range ids {
		m, e := s.Get(ctx, "ws", id)
		if e != nil || m.State != "accepted" {
			t.Fatal("reimport demoted existing row", m, e)
		}
	}
	empty, e := s.ImportGoverned(ctx, "ws", "u", ImportRequest{Kind: "custom"})
	if e != nil || empty.Imported != 0 || empty.ImportID == "" {
		t.Fatal(empty, e)
	}
	var count int
	db.Reader.QueryRow(`SELECT count(*) FROM governed_imports`).Scan(&count)
	if count != 2 {
		t.Fatal("empty import persisted a batch", count)
	}
}
func TestSourceGovernanceVisibilityAndParse(t *testing.T) {
	s, _ := memoryFixture(t)
	ctx := context.Background()
	n := DefaultNewMemory()
	n.Scope = Workspace
	n.Kind = "fact"
	n.Body = "shared"
	a, e := s.Save(ctx, "ws", "u", []NewMemory{n})
	if e != nil {
		t.Fatal(e)
	}
	n.Body = "private"
	n.Visibility = "private"
	b, e := s.Save(ctx, "ws", "u", []NewMemory{n})
	if e != nil {
		t.Fatal(e)
	}
	m, e := s.Merge(ctx, "ws", "u", MergeRequest{IDs: []string{a[0].ID, b[0].ID}, Title: "combined", Body: "combined new"})
	if e != nil || m.Visibility != "private" {
		t.Fatal(m, e)
	}
	if _, e = s.Split(ctx, "ws", "u", m.ID, SplitRequest{Parts: make([]SplitPart, 101)}); e == nil {
		t.Fatal("fanout unbounded")
	}
	fallback := parseGovernanceFile("custom", "## Empty")
	if len(fallback) != 1 || fallback[0].Title != "Governance rules" || fallback[0].Body != "## Empty" {
		t.Fatal("source heading-only fallback", fallback)
	}
	label := "<rules>"
	imp, e := s.ImportGoverned(ctx, "ws", "u", ImportRequest{Kind: "custom", Content: "HTML provenance rules", Label: &label})
	if e != nil {
		t.Fatal(e)
	}
	imports, e := s.ListGovernedImports(ctx, "ws")
	if e != nil || len(imports) != 1 || imports[0].ID != imp.ImportID {
		t.Fatal(imports, e)
	}
	imported, e := s.Get(ctx, "ws", imports[0].MemoryIDs[0])
	if e != nil || imported.ProvenanceJSON == nil || *imported.ProvenanceJSON != `{"op":"import","kind":"custom","label":"<rules>"}` {
		t.Fatal("source provenance string not HTML escaped", imported, e)
	}
	rows := parseGovernanceFile("cursorrules", "## Empty\n\n## Rule\n\nAlways test.\n")
	if len(rows) != 1 || rows[0].Kind != "constraint" || rows[0].Title != "Rule" || rows[0].Body != "Always test." || rows[0].Collection != "platform-map" || rows[0].Visibility != "shared" {
		t.Fatal(rows)
	}
}

func TestSourceGovernanceParserAndStateVectors(t *testing.T) {
	s, _ := memoryFixture(t)
	ctx := context.Background()
	n := DefaultNewMemory()
	n.Scope = Workspace
	n.Body = "state vector"
	saved, e := s.Save(ctx, "ws", "u", []NewMemory{n})
	if e != nil {
		t.Fatal(e)
	}
	for _, state := range []string{"suggested", "accepted", "stale", "contradicted"} {
		m, e := s.SetState(ctx, "ws", saved[0].ID, state)
		if e != nil || m.State != state {
			t.Fatal(state, m, e)
		}
	}
	for _, state := range []string{"unknown", "", "ACCEPTED", "active"} {
		if _, e := s.SetState(ctx, "ws", saved[0].ID, state); e == nil {
			t.Fatal("invalid state", state)
		}
	}
	rows := parseGovernanceFile("agents-md", "# My File\n\nPreamble.\n\n## Section A\n\nBody A.\n\n## Section B\n\nBody B.\n")
	if len(rows) != 3 || rows[0].Title != "My File" || !strings.Contains(rows[0].Body, "Preamble") || rows[1].Title != "Section A" || !strings.Contains(rows[1].Body, "Body A") || rows[2].Title != "Section B" || !strings.Contains(rows[2].Body, "Body B") {
		t.Fatal(rows)
	}
	rows = parseGovernanceFile("custom", "Just some flat rules.\nLine 2.")
	if len(rows) != 1 || !strings.Contains(rows[0].Body, "flat rules") {
		t.Fatal(rows)
	}
	for _, m := range parseGovernanceFile("agents-md", "## Empty\n\n## Has content\n\nActual body.") {
		if strings.TrimSpace(m.Body) == "" {
			t.Fatal("empty section", m)
		}
	}
	rows = parseGovernanceFile("agents-md", "## Build commands\n\ncargo build --workspace")
	if len(rows) != 1 || rows[0].Kind != "fact" || len(rows[0].Tags) != 1 || rows[0].Tags[0] != "agents-md" {
		t.Fatal(rows)
	}
	if rows := parseGovernanceFile("claude-md", ""); len(rows) != 0 {
		t.Fatal(rows)
	}
}
func TestSourceGovernanceMetadataTransactionsAndVisibility(t *testing.T) {
	s, db := memoryFixture(t)
	ctx := context.Background()
	n := DefaultNewMemory()
	n.Scope = Workspace
	n.Kind = "fact"
	n.Body = "searchable alpha source"
	a, e := s.Save(ctx, "ws", "u", []NewMemory{n})
	if e != nil {
		t.Fatal(e)
	}
	n.Body = "searchable beta source"
	b, e := s.Save(ctx, "ws", "u", []NewMemory{n})
	if e != nil {
		t.Fatal(e)
	}
	merged, e := s.Merge(ctx, "ws", "u", MergeRequest{IDs: []string{a[0].ID, b[0].ID, a[0].ID}, Title: "merged", Body: a[0].Body})
	if e != nil || merged.ID != a[0].ID || merged.SupersededBy != nil {
		t.Fatal(merged, e)
	}
	text := "searchable"
	hits, e := s.Search(ctx, "ws", MemoryQuery{Text: &text, Mode: Keyword, K: 10})
	if e != nil {
		t.Fatal(e)
	}
	foundA, foundB := false, false
	for _, hit := range hits {
		foundA = foundA || hit.Memory.ID == a[0].ID
		foundB = foundB || hit.Memory.ID == b[0].ID
	}
	if !foundA || foundB {
		t.Fatal("merge search projection", hits)
	}
	n.Body = "private source"
	n.Visibility = "private"
	p, e := s.Save(ctx, "ws", "u", []NewMemory{n})
	if e != nil {
		t.Fatal(e)
	}
	private, e := s.Merge(ctx, "ws", "u", MergeRequest{IDs: []string{merged.ID, p[0].ID}, Title: "private", Body: "private combined"})
	if e != nil || private.Visibility != "private" {
		t.Fatal(private, e)
	}
	viewer := "other"
	if _, e = s.GetVisible(ctx, "ws", private.ID, &viewer); e == nil {
		t.Fatal("private merge widened")
	}
	split, e := s.Split(ctx, "ws", "u", private.ID, SplitRequest{Parts: []SplitPart{{Title: "one", Body: "private child one"}, {Title: "two", Body: "private child two"}}})
	if e != nil {
		t.Fatal(e)
	}
	for _, child := range split.Memories {
		if child.Visibility != "private" {
			t.Fatal("split widened", child)
		}
	}
	n.Visibility = "shared"
	n.Body = "transaction source one"
	ta, e := s.Save(ctx, "ws", "u", []NewMemory{n})
	if e != nil {
		t.Fatal(e)
	}
	n.Body = "transaction source two"
	tb, e := s.Save(ctx, "ws", "u", []NewMemory{n})
	if e != nil {
		t.Fatal(e)
	}
	_, e = db.Writer.Exec(`CREATE TRIGGER reject_governance_source BEFORE UPDATE OF active ON memories WHEN OLD.id='` + tb[0].ID + `' AND NEW.active=0 BEGIN SELECT RAISE(ABORT,'private rollback control'); END`)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.Merge(ctx, "ws", "u", MergeRequest{IDs: []string{ta[0].ID, tb[0].ID}, Title: "failed", Body: "transaction destination"}); e == nil {
		t.Fatal("trigger not exercised")
	}
	for _, id := range []string{ta[0].ID, tb[0].ID} {
		m, e := s.Get(ctx, "ws", id)
		if e != nil || !m.Active || m.ProvenanceJSON != nil {
			t.Fatal("record transaction partially applied", m, e)
		}
	}
	var provenance *string
	if e = db.Reader.QueryRow(`SELECT provenance_json FROM memories WHERE body='transaction destination'`).Scan(&provenance); e != nil || provenance != nil {
		t.Fatal("save precedes failed record transaction, provenance must rollback", provenance, e)
	}
}
