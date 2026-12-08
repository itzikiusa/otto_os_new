package agentrefs

import (
	"errors"
	"fmt"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"strings"
	"testing"
)

func sourceValue(t *testing.T, raw string) any {
	t.Helper()
	value, err := orderedjson.Decode([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return value
}
func mustKind(t *testing.T, key string) Kind {
	t.Helper()
	kind, ok := KindOf(key)
	if !ok {
		t.Fatal("source kind missing", key)
	}
	return kind
}
func sourceCandidates(t *testing.T) []Candidate {
	kind := mustKind(t, "workflow")
	a := CandidatesFrom(kind, sourceValue(t, `[{"id":"W1","workspace_id":"ws-a","name":"PR Reviewer — Go","graph":{"big":true}},{"id":"W2","workspace_id":"ws-a","name":"Nightly"}]`), &Listing{ID: "ws-a", Name: "Alpha"})
	b := CandidatesFrom(kind, sourceValue(t, `[{"id":"W3","workspace_id":"ws-b","name":"nightly"},{"id":"W4","workspace_id":"ws-b","name":"Release notes"}]`), &Listing{ID: "ws-b", Name: "Beta"})
	return append(a, b...)
}
func pointer(s string) *string { return &s }

// Maps source every_kind_is_well_formed, preserving all eighteen literal kinds.
func TestSourceEveryKindIsWellFormed(t *testing.T) {
	kinds := Kinds()
	if len(kinds) != 18 {
		t.Fatal("source kind count changed")
	}
	seen := map[string]bool{}
	for _, kind := range kinds {
		if seen[kind.Key] || len(kind.Names) == 0 || !strings.HasPrefix(kind.List, "/api/v1/") {
			t.Fatal("invalid source kind", kind.Key)
		}
		seen[kind.Key] = true
		if strings.Contains(kind.List, "{ws}") != (kind.Scope != Global) {
			t.Fatal("scope/list drift", kind.Key)
		}
		if kind.Keep != nil {
			found := false
			for _, field := range kind.Keep {
				found = found || field == "id"
			}
			if !found {
				t.Fatal("projection lost id", kind.Key)
			}
		}
	}
	if !mustKind(t, "issue_account").SoleDefault {
		t.Fatal("source sole account default lost")
	}
	if _, ok := KindOf("nope"); ok {
		t.Fatal("unknown kind invented")
	}
}
func TestSourceMatchIDThenNamesAndPreferredWorkspace(t *testing.T) {
	kind := mustKind(t, "workflow")
	candidates := sourceCandidates(t)
	if got := MatchRef(kind, candidates, "W4", nil); got.Kind != One || got.Candidate.ID != "W4" || got.By.Kind != ByID {
		t.Fatal("id precedence")
	}
	if got := MatchRef(kind, candidates, "release NOTES", pointer("ws-a")); got.Kind != One || got.Candidate.ID != "W4" || got.By.Field != 0 || got.Candidate.WorkspaceName == nil || *got.Candidate.WorkspaceName != "Beta" {
		t.Fatal("source name matching")
	}
	if got := MatchRef(kind, candidates, "nightly", nil); got.Kind != Ambiguous || len(got.Hits) != 2 {
		t.Fatal("ambiguity lost")
	}
	if got := MatchRef(kind, candidates, "nightly", pointer("ws-b")); got.Kind != One || got.Candidate.ID != "W3" {
		t.Fatal("preferred workspace did not settle")
	}
	if got := MatchRef(kind, candidates, "nope", nil); got.Kind != None {
		t.Fatal("unknown matched")
	}
}
func TestSourceErrorsListCandidatesAndNearMisses(t *testing.T) {
	kind := mustKind(t, "workflow")
	candidates := sourceCandidates(t)
	hits := []Candidate{candidates[1], candidates[2]}
	err := AmbiguousError(kind, "workflow_id", "nightly", hits)
	var problem core.Error
	if !errors.As(err, &problem) || problem.Kind != core.Conflict || !strings.Contains(err.Error(), "W2") || !strings.Contains(err.Error(), "W3") || !strings.Contains(err.Error(), "Beta") {
		t.Fatal("source ambiguity listing", err)
	}
	text := NotFoundError(kind, "workflow_id", "release", candidates).Error()
	if !strings.Contains(text, "Closest matches") || !strings.Contains(text, "W4") || strings.Contains(text, "W1") {
		t.Fatal("near misses changed", text)
	}
	text = NotFoundError(kind, "workflow_id", "zz", candidates).Error()
	if !strings.Contains(text, "Available") || !strings.Contains(text, "W1") || !strings.Contains(text, "W4") {
		t.Fatal("available listing changed")
	}
	if !strings.Contains(NotFoundError(kind, "workflow_id", "", candidates).Error(), "workflow_id is required") {
		t.Fatal("missing arg error")
	}
	if !strings.Contains(NotFoundError(kind, "workflow_id", "x", nil).Error(), "list_workflows") {
		t.Fatal("empty listing recovery tool")
	}
}
func TestSourceProjectionNestedRowsAndNumericID(t *testing.T) {
	kind := mustKind(t, "workflow")
	candidates := sourceCandidates(t)
	raw, err := orderedjson.Marshal(candidates[0].JSON(kind, pointer("ws-a")))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "graph") || !strings.Contains(string(raw), `"workspace_name":"Alpha"`) || !strings.Contains(string(raw), `"current":true`) {
		t.Fatal("source projection/annotation")
	}
	rooms := CandidatesFrom(mustKind(t, "agent_room"), sourceValue(t, `[{"room":{"id":"R1","workspace_id":"ws","name":"Standup"},"members":[]}]`), &Listing{ID: "ws", Name: "W"})
	if len(rooms) != 1 || rooms[0].ID != "R1" || rooms[0].Label != "Standup" {
		t.Fatal("nested room rows")
	}
	requests := CandidatesFrom(mustKind(t, "api_request"), sourceValue(t, `{"requests":[{"id":"Q1","name":"Login"}],"collections":[]}`), &Listing{ID: "ws", Name: "W"})
	if len(requests) != 1 || requests[0].ID != "Q1" {
		t.Fatal("keyed requests")
	}
	vaults := CandidatesFrom(mustKind(t, "vault"), sourceValue(t, `[{"id":1,"name":"Platform Docs"}]`), &Listing{ID: "ws", Name: "W"})
	if len(vaults) != 1 || vaults[0].ID != "1" || vaults[0].WorkspaceID != nil {
		t.Fatal("numeric/library source identity")
	}
	stories := CandidatesFrom(mustKind(t, "product_story"), sourceValue(t, `[{"id":"S1","source_key":"GS-123","title":"Promo"}]`), nil)
	if got := MatchRef(mustKind(t, "product_story"), stories, "gs-123", nil); got.Kind != One || got.By.Field != 0 {
		t.Fatal("source key priority")
	}
}
func TestSourceLooksLikeIDAndASCIIOnlyNames(t *testing.T) {
	for _, id := range []string{"01KZTKNK3Z8N6VD9Q0MTDQSJ3V", "42", " 42 "} {
		if !LooksLikeID(id) {
			t.Fatal("source id rejected")
		}
	}
	for _, name := range []string{"bo_tools", "PR Reviewer", "01kztknk3z8n6vd9q0mtdqsj3v", "", "1234567890123", "01IZTKNK3Z8N6VD9Q0MTDQSJ3V"} {
		if LooksLikeID(name) {
			t.Fatal("source name broadened into id")
		}
	}
	kind := mustKind(t, "workflow")
	candidates := CandidatesFrom(kind, sourceValue(t, `[{"id":"x","name":"ΟΣ"}]`), nil)
	if got := MatchRef(kind, candidates, "ος", nil); got.Kind != None {
		t.Fatal("source ASCII-only match broadened to Unicode folding")
	}
}
func TestSourceStatusErrorClassesStripOnlyOwnPrefix(t *testing.T) {
	for _, tt := range []struct {
		status int
		body   string
		kind   core.Kind
		detail string
	}{{404, `{"message":"not found: workflow"}`, core.NotFound, "workflow"}, {403, `{"message":"forbidden: requires x"}`, core.Forbidden, "requires x"}, {400, `{"message":"invalid: field"}`, core.Invalid, "field"}, {409, `{"message":"conflict: duplicate"}`, core.Conflict, "duplicate"}, {500, `{"message":"actual failure"}`, core.Upstream, "500 Internal Server Error: actual failure"}} {
		var problem core.Error
		err := StatusError(tt.status, tt.body)
		if !errors.As(err, &problem) || problem.Kind != tt.kind || problem.Detail != tt.detail {
			t.Fatal("source error class/message", err)
		}
	}
}

func TestSourceCandidateContainerAndOwnershipQuirks(t *testing.T) {
	requests := mustKind(t, "api_request")
	if rows := RowsOf(requests, sourceValue(t, `[{"id":"Q","name":"bare"}]`)); len(rows) != 0 {
		t.Fatal("source configured rows key does not fall back to bare array")
	}
	rooms := mustKind(t, "agent_room")
	if rows := CandidatesFrom(rooms, sourceValue(t, `[{"id":"fallback","room":null}]`), nil); len(rows) != 0 {
		t.Fatal("present null nested row incorrectly fell back to wrapper")
	}
	workflow := mustKind(t, "workflow")
	rows := CandidatesFrom(workflow, sourceValue(t, `[{"id":1.0,"workspace_id":"other","name":"  "}]`), &Listing{ID: "listed", Name: "Listed"})
	if len(rows) != 1 || rows[0].ID != "1.0" || rows[0].Label != "  " || rows[0].WorkspaceID == nil || *rows[0].WorkspaceID != "other" || rows[0].WorkspaceName != nil {
		t.Fatal("source numeric kind/raw label/own-workspace rules changed")
	}
}
func TestSourceRecoveryListsCapOnlyErrorOutput(t *testing.T) {
	kind := mustKind(t, "workflow")
	candidates := []Candidate{}
	for i := 0; i < 30; i++ {
		candidates = append(candidates, Candidate{ID: fmt.Sprintf("id%02d", i), Label: "label"})
	}
	text := NotFoundError(kind, "workflow_id", "x", candidates).Error()
	if !strings.Contains(text, "id24") || strings.Contains(text, "id25") || !strings.Contains(text, "and 5 more") || !strings.Contains(text, "searched 30 workflows") {
		t.Fatal("source recovery-output cap changed candidate set")
	}
	text = AmbiguousError(kind, "workflow_id", "label", candidates).Error()
	if !strings.Contains(text, "matches 30 workflows") || strings.Contains(text, "id25") || strings.Contains(text, "and 5 more") {
		t.Fatal("source ambiguity cap/message differs")
	}
}
func TestSourceKindMetadataIsImmutableAcrossConsumers(t *testing.T) {
	kinds := Kinds()
	kinds[0].Key = "changed"
	kinds[0].Names[0] = "changed"
	kinds[0].Keep[0] = "changed"
	kind := mustKind(t, "workspace")
	if kind.Names[0] != "name" || kind.Keep[0] != "id" {
		t.Fatal("consumer mutated shared source kind literals")
	}
}
