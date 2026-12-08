package mcprepo

import (
	"errors"
	"otto/internal/core"
	"otto/internal/mcp"
	"otto/internal/mcp/profiles"
	"reflect"
	"testing"
)

func TestSourceProfileSeedsCRUDUniqueNamesAndDefault(t *testing.T) {
	store := fixture(t)
	repo := NewProfiles(store)
	all, err := repo.List(bg)
	if err != nil || len(all) != 5 || all[0].ID != "full" {
		t.Fatal(all, err)
	}
	for _, preset := range profiles.Presets() {
		row, err := repo.Get(bg, preset.ID)
		if err != nil || row.Name != preset.Name || row.AllTools != preset.AllTools || !reflect.DeepEqual(row.Groups, preset.Groups) || !row.Builtin {
			t.Fatal(row, err)
		}
	}
	full, err := repo.Get(bg, "full")
	if err != nil || !full.AllTools || !full.Locked || !full.Builtin || !full.IsDefault {
		t.Fatal(full, err)
	}
	fields := mcp.ProfileFields{Name: "Data only", Groups: []string{"database"}, ExcludeTools: []string{"db_query"}}
	created, err := repo.Create(bg, fields, nil)
	if err != nil || created.Builtin || created.Locked || created.IsDefault || !reflect.DeepEqual(created.ExcludeTools, []string{"db_query"}) {
		t.Fatal(created, err)
	}
	var domain core.Error
	if _, err := repo.Create(bg, mcp.ProfileFields{Name: "data ONLY"}, nil); !errors.As(err, &domain) || domain.Kind != core.Conflict {
		t.Fatal("case-insensitive duplicate accepted", err)
	}
	fields.IncludeTools = []string{"list_workspaces"}
	if changed, err := repo.Update(bg, created.ID, fields); err != nil || !reflect.DeepEqual(changed.IncludeTools, fields.IncludeTools) {
		t.Fatal(changed, err)
	}
	if _, err := repo.SetDefault(bg, "database"); err != nil {
		t.Fatal(err)
	}
	if row, err := repo.Default(bg); err != nil || row.ID != "database" {
		t.Fatal(row, err)
	}
	if _, err := repo.Delete(bg, "database"); err != nil {
		t.Fatal(err)
	}
	if row, err := repo.Default(bg); err != nil || row.ID != "full" {
		t.Fatal(row, err)
	}
	if _, err := repo.Delete(bg, "full"); !errors.As(err, &domain) || domain.Kind != core.Invalid {
		t.Fatal(err)
	}
	if _, err := repo.Update(bg, "full", mcp.ProfileFields{Name: "Everything"}); !errors.As(err, &domain) || domain.Kind != core.Invalid {
		t.Fatal(err)
	}
	if _, err := repo.SetDefault(bg, "missing"); !errors.As(err, &domain) || domain.Kind != core.NotFound {
		t.Fatal(err)
	}
	if _, err := store.Writer.Exec(`UPDATE mcp_profiles SET is_default=1 WHERE id='git'`); err == nil {
		t.Fatal("second default index absent")
	}
	if _, err := repo.Delete(bg, created.ID); err != nil {
		t.Fatal(err)
	}
}
func TestSourceProfileResolveOrderUnknownDedupAndFallback(t *testing.T) {
	repo := NewProfiles(fixture(t))
	rows, err := repo.Resolve(bg, []string{"database", "gone", "issues", "database"})
	if err != nil || len(rows) != 2 || rows[0].ID != "database" || rows[1].ID != "issues" {
		t.Fatal(rows, err)
	}
	for _, ids := range [][]string{nil, {"gone"}} {
		if rows, err := repo.Resolve(bg, ids); err != nil || len(rows) != 1 || rows[0].ID != "full" {
			t.Fatal(rows, err)
		}
	}
	if _, err := repo.SetDefault(bg, "cloud"); err != nil {
		t.Fatal(err)
	}
	if rows, err := repo.Resolve(bg, []string{"default"}); err != nil || len(rows) != 1 || rows[0].ID != "cloud" {
		t.Fatal(rows, err)
	}
}
func TestSourceAutoApproveRulePersistenceAndApplicableScope(t *testing.T) {
	store := fixture(t)
	repo := NewAutoApprove(store)
	first, err := repo.Create(bg, mcp.NewAutoApproveRule{Name: "Git", Enabled: true, Scope: "global", TargetKind: "category", Target: "Git", CreatedBy: "u"})
	if err != nil {
		t.Fatal(err)
	}
	local, err := repo.Create(bg, mcp.NewAutoApproveRule{Name: "PR", Enabled: true, Scope: "workspace", WorkspaceID: ptr("ws"), TargetKind: "tool", Target: "create_pr", Note: ptr("fixture note"), CreatedBy: "u"})
	if err != nil {
		t.Fatal(err)
	}
	if rows, err := repo.List(bg); err != nil || len(rows) != 2 || rows[0].ID != first.ID || rows[1].ID != local.ID {
		t.Fatal(rows, err)
	}
	if rows, err := repo.ListApplicable(bg, ptr("ws"), nil); err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	if rows, err := repo.ListApplicable(bg, nil, nil); err != nil || len(rows) != 1 || rows[0].ID != first.ID {
		t.Fatal(rows, err)
	}
	changed, err := repo.Update(bg, local.ID, AutoApprovePatch{Enabled: ptr(false)})
	if err != nil || changed.Enabled || changed.Name != "PR" || changed.Note == nil || *changed.Note != "fixture note" || changed.Target != "create_pr" {
		t.Fatal(changed, err)
	}
	if rows, err := repo.ListApplicable(bg, ptr("ws"), nil); err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	if _, err := repo.Create(bg, mcp.NewAutoApproveRule{Name: "duplicate", Enabled: true, Scope: "global", TargetKind: "category", Target: "Git", CreatedBy: "u"}); err == nil {
		t.Fatal("duplicate target scope accepted")
	}
	if err := repo.Delete(bg, first.ID); err != nil {
		t.Fatal(err)
	}
	var domain core.Error
	if err := repo.Delete(bg, first.ID); !errors.As(err, &domain) || domain.Kind != core.NotFound {
		t.Fatal(err)
	}
}
