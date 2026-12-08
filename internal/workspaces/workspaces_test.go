package workspaces

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/state"
)

func fixture(t *testing.T) (*Repo, *state.Store, identity.User) {
	t.Helper()
	s, err := state.Open(context.Background(), filepath.Join(t.TempDir(), "workspace.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	u, err := identity.New(s).Create(context.Background(), "creator", "hash", "Creator", false)
	if err != nil {
		t.Fatal(err)
	}
	return New(s), s, u
}

func problem(t *testing.T, err error, kind core.Kind, text string) {
	t.Helper()
	var p core.Error
	if !errors.As(err, &p) || p.Kind != kind || (text != "" && p.Detail != text) {
		t.Fatalf("error=%#v want %v %q", err, kind, text)
	}
}

func object(value any) map[string]any { return value.(map[string]any) }
func request(t *testing.T, raw string) UpdateWorkspaceContextReq {
	t.Helper()
	var req UpdateWorkspaceContextReq
	if err := json.Unmarshal([]byte(raw), &req); err != nil {
		t.Fatal(err)
	}
	return req
}
func newWorkspace(t *testing.T, r *Repo, user identity.User) Workspace {
	t.Helper()
	w, err := r.Create(context.Background(), "Mine", "/Users/old account/Projects/../literal", user.ID)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func TestEnsureScratchIsIdempotentAndHeals(t *testing.T) {
	r, s, _ := fixture(t)
	ctx := context.Background()
	w, err := r.EnsureScratch(ctx, "/Users/me")
	if err != nil || w.ID != ScratchWorkspaceID || !w.IsSystem() || w.Name != "Scratch" || w.RootPath != "/Users/me" || w.Archived {
		t.Fatalf("scratch=%+v err=%v", w, err)
	}
	initialCreated := w.CreatedAt
	if members, err := r.Members(ctx, w.ID); err != nil || len(members) != 0 {
		t.Fatalf("scratch members=%+v err=%v", members, err)
	}
	settings := any(map[string]any{"keep": "user-settings"})
	name, path, archived := "Not Scratch", "/elsewhere", true
	if _, err := r.Update(ctx, w.ID, &name, &path, &settings, &archived); err != nil {
		t.Fatal(err)
	}
	healed, err := r.EnsureScratch(ctx, "/Users/new home")
	if err != nil || healed.Archived || healed.Name != "Scratch" || healed.RootPath != "/Users/new home" || healed.CreatedAt != initialCreated || object(healed.Settings)["keep"] != "user-settings" {
		t.Fatalf("healed=%+v err=%v", healed, err)
	}
	var count int
	if err := s.Reader.QueryRow("SELECT count(*) FROM workspaces WHERE id='scratch'").Scan(&count); err != nil || count != 1 {
		t.Fatalf("scratch count=%d err=%v", count, err)
	}
}

func TestListUserVariantsOmitScratchButListAllIncludesIt(t *testing.T) {
	r, _, user := fixture(t)
	ctx := context.Background()
	if _, err := r.EnsureScratch(ctx, "/Users/me"); err != nil {
		t.Fatal(err)
	}
	w := newWorkspace(t, r, user)
	if err := r.SetMember(ctx, ScratchWorkspaceID, user.ID, Viewer); err != nil {
		t.Fatal(err)
	}
	all, err := r.ListAll(ctx)
	if err != nil || len(all) != 2 {
		t.Fatalf("all=%+v err=%v", all, err)
	}
	listed, err := r.ListUserAll(ctx)
	if err != nil || len(listed) != 1 || listed[0].ID != w.ID {
		t.Fatalf("user all=%+v err=%v", listed, err)
	}
	joined, err := r.ListForUser(ctx, user.ID)
	if err != nil || len(joined) != 2 {
		t.Fatalf("joined=%+v err=%v", joined, err)
	}
	joined, err = r.ListUserForUser(ctx, user.ID)
	if err != nil || len(joined) != 1 || joined[0].Workspace.ID != w.ID || joined[0].MyRole != Admin {
		t.Fatalf("user joined=%+v err=%v", joined, err)
	}
}

func TestRoleOfGivesEditorOnScratchAndAdminToRoot(t *testing.T) {
	r, _, user := fixture(t)
	ctx := context.Background()
	root := user
	root.IsRoot = true
	for _, id := range []string{ScratchWorkspaceID, "absent-workspace"} {
		role, err := r.RoleOf(ctx, root, id)
		if err != nil || role == nil || *role != Admin {
			t.Fatalf("root role=%v err=%v", role, err)
		}
	}
	role, err := r.RoleOf(ctx, user, ScratchWorkspaceID)
	if err != nil || role == nil || *role != Editor {
		t.Fatalf("scratch role=%v err=%v", role, err)
	}
	role, err = r.RoleOf(ctx, user, "absent-workspace")
	if err != nil || role != nil {
		t.Fatalf("absent role=%v err=%v", role, err)
	}
}

func TestCreateTypedJSONLiteralPathsAndSourcePartialFailure(t *testing.T) {
	r, s, user := fixture(t)
	w := newWorkspace(t, r, user)
	if len(w.ID) != 26 || w.Archived || w.IsSystem() || w.RootPath != "/Users/old account/Projects/../literal" || len(object(w.Settings)) != 0 {
		t.Fatalf("created=%+v", w)
	}
	members, err := r.Members(context.Background(), w.ID)
	if err != nil || len(members) != 1 || members[0].UserID != user.ID || members[0].Role != Admin {
		t.Fatalf("members=%+v err=%v", members, err)
	}
	encoded, err := json.Marshal(w)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &fields); err != nil {
		t.Fatal(err)
	}
	if len(fields) != 6 {
		t.Fatalf("workspace JSON=%s", encoded)
	}
	for _, field := range []string{"id", "name", "root_path", "settings", "archived", "created_at"} {
		if _, ok := fields[field]; !ok {
			t.Fatalf("missing %s", field)
		}
	}
	_, err = r.Create(context.Background(), "Orphan", "~/preserve-this", "missing-user")
	problem(t, err, core.Internal, "")
	var path string
	if err := s.Reader.QueryRow("SELECT root_path FROM workspaces WHERE name='Orphan'").Scan(&path); err != nil || path != "~/preserve-this" {
		t.Fatalf("source create commits workspace before membership failure: %q %v", path, err)
	}
}

func TestListOrderingAndEmptyCollections(t *testing.T) {
	r, s, user := fixture(t)
	ctx := context.Background()
	for _, list := range []func() ([]Workspace, error){func() ([]Workspace, error) { return r.ListAll(ctx) }, func() ([]Workspace, error) { return r.ListUserAll(ctx) }} {
		items, err := list()
		if err != nil || items == nil || len(items) != 0 {
			t.Fatalf("empty=%v err=%v", items, err)
		}
	}
	joined, err := r.ListForUser(ctx, "none")
	if err != nil || joined == nil || len(joined) != 0 {
		t.Fatalf("empty joined=%v err=%v", joined, err)
	}
	a := newWorkspace(t, r, user)
	b := newWorkspace(t, r, user)
	c := newWorkspace(t, r, user)
	for i, w := range []Workspace{a, b, c} {
		archived := i == 0
		if _, err := s.Writer.Exec("UPDATE workspaces SET archived=?, created_at=? WHERE id=?", archived, fmt.Sprintf("202%d-01-01T00:00:00Z", i), w.ID); err != nil {
			t.Fatal(err)
		}
	}
	all, err := r.ListAll(ctx)
	if err != nil || len(all) != 3 || all[0].ID != b.ID || all[1].ID != c.ID || all[2].ID != a.ID {
		t.Fatalf("order=%+v err=%v", all, err)
	}
}

func TestMembershipUpsertRemovalAndReplacementRollback(t *testing.T) {
	r, s, user := fixture(t)
	ctx := context.Background()
	w := newWorkspace(t, r, user)
	bob, err := identity.New(s).Create(ctx, "Bob", "hash", "B", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.SetMember(ctx, w.ID, bob.ID, Viewer); err != nil {
		t.Fatal(err)
	}
	if err := r.SetMember(ctx, w.ID, bob.ID, Editor); err != nil {
		t.Fatal(err)
	}
	members, err := r.Members(ctx, w.ID)
	if err != nil || len(members) != 2 || members[0].Username != "Bob" || members[0].Role != Editor {
		t.Fatalf("members=%+v err=%v", members, err)
	}
	problem(t, r.ReplaceMembers(ctx, w.ID, []SetMemberEntry{{UserID: user.ID, Role: Admin}, {UserID: user.ID, Role: Viewer}}), core.Invalid, "duplicate workspace member")
	problem(t, r.ReplaceMembers(ctx, w.ID, []SetMemberEntry{{UserID: bob.ID, Role: Admin}, {UserID: "missing", Role: Viewer}}), core.Invalid, "workspace member does not exist")
	unchanged, err := r.Members(ctx, w.ID)
	if err != nil || !reflect.DeepEqual(unchanged, members) {
		t.Fatalf("replacement lost prior access: %+v %v", unchanged, err)
	}
	if err := r.ReplaceMembers(ctx, w.ID, []SetMemberEntry{{UserID: bob.ID, Role: Viewer}}); err != nil {
		t.Fatal(err)
	}
	role, err := r.RoleOf(ctx, user, w.ID)
	if err != nil || role != nil {
		t.Fatalf("old creator role=%v %v", role, err)
	}
	if err := r.RemoveMember(ctx, w.ID, bob.ID); err != nil {
		t.Fatal(err)
	}
	if err := r.RemoveMember(ctx, w.ID, bob.ID); err != nil {
		t.Fatal("remove must be idempotent", err)
	}
	if err := r.ReplaceMembers(ctx, "missing", nil); err != nil {
		t.Fatal("empty replacement has source no-op semantics", err)
	}
	problem(t, r.SetMember(ctx, w.ID, "missing", Viewer), core.Internal, "")
}

func TestUpdatePreservesContextAndAppliesFieldsAtomically(t *testing.T) {
	r, s, user := fixture(t)
	ctx := context.Background()
	w := newWorkspace(t, r, user)
	if _, err := s.Writer.Exec("UPDATE workspaces SET settings_json=? WHERE id=?", `{"provider":"claude","context":{"memory_md":"keep","context_version":1},"unknown":{"nested":true}}`, w.ID); err != nil {
		t.Fatal(err)
	}
	settings := any(map[string]any{"provider": "codex", "context": map[string]any{"memory_md": "erase"}})
	empty, archived := "", true
	got, err := r.Update(ctx, w.ID, &empty, &empty, &settings, &archived)
	if err != nil || got.Name != "" || got.RootPath != "" || !got.Archived || object(object(got.Settings)["context"])["memory_md"] != "keep" {
		t.Fatalf("updated=%+v err=%v", got, err)
	}
	if _, err := s.Writer.Exec("CREATE TRIGGER fail_workspace BEFORE UPDATE ON workspaces WHEN NEW.name='reject' BEGIN SELECT RAISE(ABORT,'reject'); END"); err != nil {
		t.Fatal(err)
	}
	name, path := "reject", "/changed"
	archived = false
	_, err = r.Update(ctx, w.ID, &name, &path, nil, &archived)
	problem(t, err, core.Internal, "")
	unchanged, err := r.Get(ctx, w.ID)
	if err != nil || unchanged.Name != "" || unchanged.RootPath != "" || !unchanged.Archived {
		t.Fatalf("partial update=%+v %v", unchanged, err)
	}
	clean := newWorkspace(t, r, user)
	got, err = r.Update(ctx, clean.ID, nil, nil, &settings, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := object(got.Settings)["context"]; ok {
		t.Fatal("generic settings cannot introduce versioned context")
	}
}

func TestIndependentConcurrentSettingsPatchesPreserveEveryField(t *testing.T) {
	r, s, user := fixture(t)
	ctx := context.Background()
	w := newWorkspace(t, r, user)
	if _, err := s.Writer.Exec("UPDATE workspaces SET settings_json=? WHERE id=?", `{"notes":"old","default_provider":"claude","api_client":{"history_max_rows":100,"allow_local":false},"context":{"memory_md":"keep","context_version":1}}`, w.ID); err != nil {
		t.Fatal(err)
	}
	patches := []any{map[string]any{"notes": "new"}, map[string]any{"default_provider": "codex"}, map[string]any{"api_client": map[string]any{"history_max_rows": 0}}, map[string]any{"api_client": map[string]any{"allow_local": true}}}
	var wg sync.WaitGroup
	results := make(chan error, len(patches))
	for _, patch := range patches {
		wg.Add(1)
		go func(p any) { defer wg.Done(); _, err := r.PatchSettings(ctx, w.ID, p); results <- err }(patch)
	}
	wg.Wait()
	close(results)
	for err := range results {
		if err != nil {
			t.Fatal(err)
		}
	}
	got, err := r.Get(ctx, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	o := object(got.Settings)
	if o["notes"] != "new" || o["default_provider"] != "codex" || object(o["api_client"])["allow_local"] != true || fmt.Sprint(object(o["api_client"])["history_max_rows"]) != "0" || object(o["context"])["memory_md"] != "keep" {
		t.Fatalf("lost settings=%+v", o)
	}
}

func TestSettingsPatchNullRemovalArrayReplacementAndValidation(t *testing.T) {
	r, _, user := fixture(t)
	ctx := context.Background()
	w := newWorkspace(t, r, user)
	if _, err := r.PatchSettings(ctx, w.ID, map[string]any{"list": []any{1, 2}, "notes": "old", "api": map[string]any{"keep": true, "remove": 1}}); err != nil {
		t.Fatal(err)
	}
	got, err := r.PatchSettings(ctx, w.ID, map[string]any{"list": []any{}, "notes": nil, "api": map[string]any{"remove": nil}})
	if err != nil {
		t.Fatal(err)
	}
	o := object(got.Settings)
	if _, ok := o["notes"]; ok {
		t.Fatal("null patch must remove")
	}
	if len(o["list"].([]any)) != 0 || object(o["api"])["keep"] != true {
		t.Fatal(o)
	}
	for _, patch := range []any{nil, []any{}, "bad", map[string]any{"context": nil}, map[string]any{"context": map[string]any{}}} {
		problem(t, ValidateSettingsPatch(patch), core.Invalid, "")
		_, err := r.PatchSettings(ctx, w.ID, patch)
		problem(t, err, core.Invalid, "")
	}
	_, err = r.PatchSettings(ctx, "missing", map[string]any{})
	problem(t, err, core.NotFound, "workspace")
}

func TestEditSettingsSerializesLatestSnapshotAndRollsBackPanic(t *testing.T) {
	r, s, user := fixture(t)
	ctx := context.Background()
	w := newWorkspace(t, r, user)
	if _, err := s.Writer.Exec("UPDATE workspaces SET settings_json=? WHERE id=?", `{"large":9007199254740993}`, w.ID); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	results := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			result, err := r.EditSettings(ctx, w.ID, func(value *any) any { object(*value)[fmt.Sprint(i)] = i; return i })
			if err == nil && result != i {
				err = fmt.Errorf("callback result=%v", result)
			}
			results <- err
		}(i)
	}
	wg.Wait()
	close(results)
	for err := range results {
		if err != nil {
			t.Fatal(err)
		}
	}
	func() {
		defer func() {
			if recover() == nil {
				t.Error("edit panic swallowed")
			}
		}()
		_, _ = r.EditSettings(ctx, w.ID, func(value *any) any { object(*value)["leak"] = true; panic("abort") })
	}()
	got, err := r.Get(ctx, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	o := object(got.Settings)
	if len(o) != 9 || fmt.Sprint(o["large"]) != "9007199254740993" {
		t.Fatalf("lost concurrent fields or integer precision=%v", o)
	}
	if _, ok := o["leak"]; ok {
		t.Fatal("panic edit committed")
	}
	_, err = r.EditSettings(ctx, "missing", func(value *any) any { return nil })
	problem(t, err, core.NotFound, "workspace settings")
}

func TestWorkspaceContextCASPreservesLegacyFieldsAndExplicitlyClears(t *testing.T) {
	r, s, user := fixture(t)
	ctx := context.Background()
	w := newWorkspace(t, r, user)
	if _, err := s.Writer.Exec("UPDATE workspaces SET settings_json=? WHERE id=?", `{"other":true,"context":{"extra_context_md":"existing","repo_rules_md":"rule"}}`, w.ID); err != nil {
		t.Fatal(err)
	}
	initial := request(t, `{"context_version":0,"goal_md":"Ship","memory_md":"UTC","references":["vault://guide"],"skills":["triage"],"soul":"careful"}`)
	got, err := r.UpdateContext(ctx, w.ID, initial)
	if err != nil {
		t.Fatal(err)
	}
	if c := object(object(got.Settings)["context"]); fmt.Sprint(c["context_version"]) != "1" || c["extra_context_md"] != "existing" {
		t.Fatal(c)
	}
	_, err = r.UpdateContext(ctx, w.ID, initial)
	problem(t, err, core.Conflict, "workspace context changed; reload before saving")
	got, err = r.UpdateContext(ctx, w.ID, request(t, `{"extra_context_md":"legacy edit"}`))
	if err != nil {
		t.Fatal(err)
	}
	c := object(object(got.Settings)["context"])
	if c["goal_md"] != "Ship" || c["memory_md"] != "UTC" || c["soul"] != "careful" {
		t.Fatal(c)
	}
	_, err = r.UpdateContext(ctx, w.ID, request(t, `{"memory_md":"unversioned"}`))
	problem(t, err, core.Invalid, "context_version is required when editing workspace knowledge")
	got, err = r.UpdateContext(ctx, w.ID, request(t, `{"context_version":2,"memory_md":"","references":[],"soul":null,"skills":null}`))
	if err != nil {
		t.Fatal(err)
	}
	c = object(object(got.Settings)["context"])
	if c["memory_md"] != "" || len(c["references"].([]any)) != 0 || c["repo_rules_md"] != "rule" {
		t.Fatal(c)
	}
	for _, key := range []string{"soul", "skills"} {
		if v, ok := c[key]; !ok || v != nil {
			t.Fatalf("explicit null %s lost: %v", key, c)
		}
	}
}

func TestConcurrentWorkspaceContextEditorsCannotBothSaveSameRevision(t *testing.T) {
	r, _, user := fixture(t)
	ctx := context.Background()
	w := newWorkspace(t, r, user)
	requests := []UpdateWorkspaceContextReq{request(t, `{"context_version":0,"memory_md":"first"}`), request(t, `{"context_version":0,"memory_md":"second"}`)}
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, req := range requests {
		go func(req UpdateWorkspaceContextReq) {
			<-start
			_, err := r.UpdateContext(ctx, w.ID, req)
			results <- err
		}(req)
	}
	close(start)
	winners := 0
	for i := 0; i < 2; i++ {
		err := <-results
		if err == nil {
			winners++
		} else {
			problem(t, err, core.Conflict, "")
		}
	}
	if winners != 1 {
		t.Fatalf("winners=%d", winners)
	}
	got, err := r.Get(ctx, w.ID)
	if err != nil || fmt.Sprint(object(object(got.Settings)["context"])["context_version"]) != "1" {
		t.Fatalf("context=%+v err=%v", got, err)
	}
}

func TestContextSurvivesStaleSettingsAndMachineRulesWithoutRevisionChange(t *testing.T) {
	r, _, user := fixture(t)
	ctx := context.Background()
	w := newWorkspace(t, r, user)
	stale := w.Settings
	if _, err := r.UpdateContext(ctx, w.ID, request(t, `{"context_version":0,"memory_md":"new memory"}`)); err != nil {
		t.Fatal(err)
	}
	if err := r.UpdateRepoRules(ctx, w.ID, "new rules"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Update(ctx, w.ID, nil, nil, &stale, nil); err != nil {
		t.Fatal(err)
	}
	got, err := r.UpdateContext(ctx, w.ID, request(t, `{"context_version":1,"goal_md":"goal"}`))
	if err != nil {
		t.Fatal(err)
	}
	c := object(object(got.Settings)["context"])
	if c["memory_md"] != "new memory" || c["repo_rules_md"] != "new rules" || fmt.Sprint(c["context_version"]) != "2" {
		t.Fatal(c)
	}
	problem(t, r.UpdateRepoRules(ctx, "missing", "x"), core.NotFound, "workspace")
}

func TestWorkspaceContextValidatesByteBoundsAndIsolation(t *testing.T) {
	r, _, user := fixture(t)
	ctx := context.Background()
	w := newWorkspace(t, r, user)
	for _, fields := range []map[string]any{
		{"goal_md": strings.Repeat("a", 32001)},
		{"memory_md": strings.Repeat("é", 16001)},
		{"references": make([]string, 101)},
		{"artifacts": []string{strings.Repeat("x", 2001)}},
		{"goal_md": strings.Repeat("a", 32000), "memory_md": strings.Repeat("b", 32000), "decisions_md": strings.Repeat("c", 1537)},
	} {
		fields["context_version"] = 0
		raw, _ := json.Marshal(fields)
		_, err := r.UpdateContext(ctx, w.ID, request(t, string(raw)))
		problem(t, err, core.Invalid, "")
	}
	_, err := r.UpdateContext(ctx, "missing", request(t, `{"context_version":0,"goal_md":"x"}`))
	problem(t, err, core.NotFound, "workspace")
	got, err := r.Get(ctx, w.ID)
	if err != nil || len(object(got.Settings)) != 0 {
		t.Fatalf("failed validation mutated workspace=%+v %v", got, err)
	}
	if _, err := r.UpdateContext(ctx, w.ID, request(t, `{"goal_md":null,"references":null}`)); err != nil {
		t.Fatal("ordinary Option null is omitted, unlike explicit skills/soul null", err)
	}
}

func TestRoleAndContextRequestJSON(t *testing.T) {
	if !(Viewer < Editor && Editor < Admin) {
		t.Fatal("source role ordering")
	}
	for _, role := range []Role{Viewer, Editor, Admin} {
		raw, err := json.Marshal(role)
		if err != nil {
			t.Fatal(err)
		}
		parsed, ok := ParseRole(role.String())
		if !ok || parsed != role || string(raw) != "\""+role.String()+"\"" {
			t.Fatalf("role=%v raw=%s", role, raw)
		}
	}
	if _, ok := ParseRole("owner"); ok {
		t.Fatal("unknown role accepted")
	}
	var role Role
	if err := json.Unmarshal([]byte(`"owner"`), &role); err == nil {
		t.Fatal("unknown JSON role accepted")
	}
	for _, raw := range []string{`{}`, `{"skills":null,"soul":null}`, `{"skills":[],"soul":"","include_memory":false,"references":[]}`} {
		req := request(t, raw)
		encoded, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		var expected, actual any
		_ = json.Unmarshal([]byte(raw), &expected)
		_ = json.Unmarshal(encoded, &actual)
		if !reflect.DeepEqual(expected, actual) {
			t.Fatalf("request omitted/null/empty mismatch: %s -> %s", raw, encoded)
		}
	}
	for _, raw := range []string{`{"skills":"bad"}`, `{"soul":42}`, `{"context_version":1.5}`, `{"references":[null]}`} {
		var req UpdateWorkspaceContextReq
		if err := json.Unmarshal([]byte(raw), &req); err == nil {
			t.Fatalf("invalid request accepted: %s", raw)
		}
	}
}

func TestMissingCorruptRowsAndRoleDecoding(t *testing.T) {
	r, s, user := fixture(t)
	ctx := context.Background()
	_, err := r.Get(ctx, "missing")
	problem(t, err, core.NotFound, "workspace")
	_, err = r.Update(ctx, "missing", nil, nil, nil, nil)
	problem(t, err, core.NotFound, "workspace")
	w := newWorkspace(t, r, user)
	if _, err := s.Writer.Exec("PRAGMA ignore_check_constraints=ON; UPDATE workspace_members SET role='unknown'"); err != nil {
		t.Fatal(err)
	}
	role, err := r.RoleOf(ctx, user, w.ID)
	if err != nil || role != nil {
		t.Fatalf("source role_of maps corrupt role to none: %v %v", role, err)
	}
	_, err = r.Members(ctx, w.ID)
	problem(t, err, core.Internal, "bad role")
	_, err = r.ListForUser(ctx, user.ID)
	problem(t, err, core.Internal, "bad role")
	for _, column := range []string{"settings_json", "created_at"} {
		if _, err := s.Writer.Exec("UPDATE workspaces SET "+column+"='bad' WHERE id=?", w.ID); err != nil {
			t.Fatal(err)
		}
		_, err = r.Get(ctx, w.ID)
		problem(t, err, core.Internal, "")
		if _, err := s.Writer.Exec("UPDATE workspaces SET settings_json='{}', created_at='2026-01-01T00:00:00Z' WHERE id=?", w.ID); err != nil {
			t.Fatal(err)
		}
	}
}
