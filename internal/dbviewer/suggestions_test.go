package dbviewer

import (
	"otto/internal/core"
	"otto/internal/dbdrivers/model"
	"strings"
	"testing"
)

type suggestionBoundary struct{ *resolutionDriver }

func (d *suggestionBoundary) CachedCompletionSnapshot(model.Config, string) *model.SchemaSnapshot {
	return nil
}
func TestNameSuggestionsReuseOnlyCurrentUsersEnforcedSnapshot(t *testing.T) {
	s, _, c, base := resolutionFixture(t)
	base.engine = model.Postgres
	driver := &suggestionBoundary{base}
	r := &resolved{driver: driver, config: model.Config{}}
	r.config.Engine = model.Postgres
	s.completions.PutSnapshot(c.ID, "bob\x00app", model.SchemaSnapshot{Objects: []model.ObjectSnap{{Name: "people", Kind: model.ObjTable}}})
	request := model.QueryRequest{Statement: "SELECT * FROM peopel", Node: testPtr("app")}
	original := core.Error{Kind: core.Upstream, Detail: "relation \"peopel\" does not exist\nSQLSTATE: 42P01"}
	got := s.withNameSuggestionsFor(c.ID, "bob", r, request, original)
	if !strings.Contains(got.Error(), "people") {
		t.Fatal("did not reuse scoped schema", got)
	}
	got = s.withNameSuggestionsFor(c.ID, "alice", r, request, original)
	if got.Error() != original.Error() {
		t.Fatal("other caller schema leaked", got)
	}
}
