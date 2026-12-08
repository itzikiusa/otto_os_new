package sessionsrepo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/sessionmodel"
	"otto/internal/state"
)

func setup(t *testing.T) (*Repo, *state.Store) {
	t.Helper()
	s, err := state.Open(context.Background(), filepath.Join(t.TempDir(), "otto.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	err = s.WithWrite(context.Background(), func(tx *sql.Tx) error {
		for _, id := range []string{"alice", "bob"} {
			if _, err := tx.Exec("INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES(?,?,?,?,0,?)", id, id, "x", id, "2026-01-01T00:00:00+00:00"); err != nil {
				return err
			}
		}
		for _, id := range []string{"w1", "w2"} {
			if _, err := tx.Exec("INSERT INTO workspaces(id,name,root_path,created_at) VALUES(?,?,?,?)", id, id, "/tmp", "2026-01-01T00:00:00+00:00"); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return New(s), s
}
func str(s string) *string { return &s }
func boolean(b bool) *bool { return &b }
func u32(n uint32) *uint32 { return &n }
func ordinaryYear(t *testing.T, v chronotime.Time) int {
	t.Helper()
	ordinary, e := v.ToTime()
	if e != nil {
		t.Fatal(e)
	}
	return ordinary.Year()
}
func input() NewSession {
	return NewSession{WorkspaceID: "w1", Kind: sessionmodel.Agent, Provider: "claude", Title: "Title", CWD: "/tmp", CreatedBy: "alice", Meta: json.RawMessage(`{}`)}
}
func create(t *testing.T, r *Repo, in NewSession) Session {
	t.Helper()
	s, err := r.Create(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	return s
}
func execute(t *testing.T, s *state.Store, q string, args ...any) {
	t.Helper()
	if err := s.WithWrite(context.Background(), func(tx *sql.Tx) error { _, err := tx.Exec(q, args...); return err }); err != nil {
		t.Fatal(err)
	}
}
func ids(rows []Session) []string {
	out := make([]string, len(rows))
	for i, row := range rows {
		out[i] = row.ID
	}
	return out
}
func sorted(v []string) []string { sort.Strings(v); return v }
func checkError(t *testing.T, err error, kind core.Kind, detail string) {
	t.Helper()
	var typed core.Error
	if !errors.As(err, &typed) || typed.Kind != kind || typed.Detail != detail {
		t.Fatalf("error=%v want kind=%v detail=%q", err, kind, detail)
	}
}

func TestCreateGetMutationsAndAttribution(t *testing.T) {
	r, s := setup(t)
	ctx := context.Background()
	before := AttributionGeneration()
	x := create(t, r, input())
	if len(x.ID) != 26 || x.Status != sessionmodel.Running || x.Archived || !x.CreatedAt.Equal(x.LastActiveAt) || AttributionGeneration() != before+1 {
		t.Fatalf("created=%+v generation=%d", x, AttributionGeneration())
	}
	if r.Pool() != s {
		t.Fatal("repo owns unexpected store")
	}
	ws, err := r.Workspace(ctx, "w1")
	if err != nil || ws.ID != "w1" {
		t.Fatalf("workspace=%+v %v", ws, err)
	}
	_, err = r.Get(ctx, "missing")
	checkError(t, err, core.NotFound, "session")
	execute(t, s, "UPDATE sessions SET last_active_at=? WHERE id=?", "2000-01-01T00:00:00+00:00", x.ID)
	if err := r.UpdateStatusKeepActivity(ctx, x.ID, sessionmodel.Exited); err != nil {
		t.Fatal(err)
	}
	x, err = r.Get(ctx, x.ID)
	if err != nil || x.Status != sessionmodel.Exited || ordinaryYear(t, x.LastActiveAt) != 2000 {
		t.Fatalf("keep activity=%+v %v", x, err)
	}
	if err := r.UpdateStatus(ctx, x.ID, sessionmodel.Working); err != nil {
		t.Fatal(err)
	}
	x, _ = r.Get(ctx, x.ID)
	if x.Status != sessionmodel.Working || ordinaryYear(t, x.LastActiveAt) == 2000 {
		t.Fatal("status transition did not touch activity")
	}
	for _, err := range []error{r.SetTitle(ctx, x.ID, "Renamed"), r.SetArchived(ctx, x.ID, true), r.SetTranscriptPath(ctx, x.ID, "/tmp/transcript.jsonl"), r.SetProviderSession(ctx, x.ID, "provider-1"), r.Touch(ctx, x.ID)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	x, _ = r.Get(ctx, x.ID)
	if x.Title != "Renamed" || !x.Archived || x.ProviderSessionID == nil || *x.ProviderSessionID != "provider-1" {
		t.Fatalf("mutations=%+v", x)
	}
	path, err := r.TranscriptPath(ctx, x.ID)
	if err != nil || path == nil || *path != "/tmp/transcript.jsonl" {
		t.Fatalf("path=%v %v", path, err)
	}
	paths, err := r.TranscriptPathsForWorkspace(ctx, "w1")
	if err != nil || len(paths) != 1 || paths[0].ID != x.ID || paths[0].Path == nil {
		t.Fatalf("paths=%+v %v", paths, err)
	}
	found, err := r.FindByProviderSession(ctx, "provider-1")
	if err != nil || found == nil || found.ID != x.ID {
		t.Fatalf("found=%v %v", found, err)
	}
	found, err = r.FindByProviderSession(ctx, "absent")
	if err != nil || found != nil {
		t.Fatalf("missing optional=%v %v", found, err)
	}
	providerIDs, err := r.ProviderSessionIDs(ctx)
	if err != nil || !reflect.DeepEqual(providerIDs, []string{"provider-1"}) {
		t.Fatalf("provider ids=%v %v", providerIDs, err)
	}
	if err := r.Delete(ctx, x.ID); err != nil {
		t.Fatal(err)
	}
	if AttributionGeneration() != before+3 {
		t.Fatal("create/provider/delete attribution invalidation mismatch")
	}
	_, err = r.Get(ctx, x.ID)
	checkError(t, err, core.NotFound, "session")
	// Source UPDATE/DELETE methods do not turn zero affected rows into NotFound.
	for _, err := range []error{r.SetTitle(ctx, "missing", "x"), r.SetArchived(ctx, "missing", true), r.Touch(ctx, "missing"), r.UpdateStatus(ctx, "missing", sessionmodel.Idle), r.UpdateStatusKeepActivity(ctx, "missing", sessionmodel.Running), r.SetTranscriptPath(ctx, "missing", "x"), r.SetMeta(ctx, "missing", json.RawMessage(`{}`)), r.MergeMeta(ctx, "missing", json.RawMessage(`{}`))} {
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestMetadataAtomicMergeReplacementAndImmutableAccounts(t *testing.T) {
	r, _ := setup(t)
	ctx := context.Background()
	x := create(t, r, input())
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			patch := json.RawMessage(fmt.Sprintf(`{"key%d":%d}`, i, i))
			if err := r.MergeMeta(ctx, x.ID, patch); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	x, _ = r.Get(ctx, x.ID)
	var meta map[string]json.RawMessage
	if err := json.Unmarshal(x.Meta, &meta); err != nil || len(meta) != 16 {
		t.Fatalf("lost concurrent merge: %s %v", x.Meta, err)
	}
	if err := r.SetMeta(ctx, x.ID, json.RawMessage(`{"handover":{"state":"old","obsolete":true},"other":1}`)); err != nil {
		t.Fatal(err)
	}
	if err := r.ReplaceMetaKeys(ctx, x.ID, json.RawMessage(`{"handover":{"state":"new"}}`)); err != nil {
		t.Fatal(err)
	}
	x, _ = r.Get(ctx, x.ID)
	if strings.Contains(string(x.Meta), "obsolete") || !strings.Contains(string(x.Meta), `"other":1`) {
		t.Fatalf("replacement=%s", x.Meta)
	}
	if err := r.MergeMeta(ctx, x.ID, json.RawMessage(`{"other":null,"handover":{"extra":true}}`)); err != nil {
		t.Fatal(err)
	}
	x, _ = r.Get(ctx, x.ID)
	if strings.Contains(string(x.Meta), `"other"`) || !strings.Contains(string(x.Meta), `"state":"new"`) {
		t.Fatal(string(x.Meta))
	}
	for _, field := range []string{"account_id", "account_label"} {
		err := r.ReplaceMetaKeys(ctx, x.ID, json.RawMessage(`{"`+field+`":null}`))
		checkError(t, err, core.Invalid, "session account is immutable; create a new session to choose another account")
	}
	if err := r.ReplaceMetaKeys(ctx, "missing", json.RawMessage(`[]`)); err != nil {
		t.Fatal("non-object replacement must be no-op", err)
	}
	if err := r.SetMeta(ctx, x.ID, json.RawMessage(`[]`)); err != nil {
		t.Fatal(err)
	}
	if err := r.MergeMeta(ctx, x.ID, json.RawMessage(`{"fresh":true}`)); err != nil {
		t.Fatal(err)
	}
	x, _ = r.Get(ctx, x.ID)
	if string(x.Meta) != `{"fresh":true}` {
		t.Fatal(string(x.Meta))
	}
}

func TestSQLFilteredListsForegroundScopesPaginationAndIndex(t *testing.T) {
	r, s := setup(t)
	ctx := context.Background()
	var all []Session
	metas := append([]string{}, sessionmodel.BackgroundSources()...)
	metas = append(metas, "manual", "Review", "")
	for i, source := range metas {
		in := input()
		in.Meta, _ = json.Marshal(map[string]string{"source": source})
		if i%2 == 1 {
			in.CreatedBy = "bob"
		}
		x := create(t, r, in)
		execute(t, s, "UPDATE sessions SET created_at=? WHERE id=?", fmt.Sprintf("2026-01-01T00:00:%02d+00:00", i), x.ID)
		x, _ = r.Get(ctx, x.ID)
		all = append(all, x)
	}
	for _, raw := range []string{`{}`, `{"source":7}`, `{"source":null}`, `{"source":["review"]}`} {
		in := input()
		in.Meta = json.RawMessage(raw)
		all = append(all, create(t, r, in))
	}
	in := input()
	in.Kind = sessionmodel.Connection
	in.Meta = json.RawMessage(`{"source":"review"}`)
	connection := create(t, r, in)
	all = append(all, connection)
	scopes := []Scope{{WorkspaceID: "w1"}}
	rows, err := r.ListFiltered(ctx, scopes, ListFilter{Foreground: boolean(true)})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{}
	for _, x := range all {
		if x.Kind != sessionmodel.Agent || x.IsForegroundAgent() {
			want = append(want, x.ID)
		}
	}
	if !reflect.DeepEqual(sorted(ids(rows)), sorted(want)) {
		t.Fatalf("foreground got=%v want=%v", ids(rows), want)
	}
	rows, err = r.ListFiltered(ctx, scopes, ListFilter{Foreground: boolean(false)})
	if err != nil || len(rows) != 26 {
		t.Fatalf("background=%d %v", len(rows), err)
	}
	rows, err = r.ListFiltered(ctx, scopes, ListFilter{Foreground: boolean(true), WithSources: []string{"review", "channel"}})
	if err != nil || len(rows) != len(want)+2 {
		t.Fatalf("with_sources=%d %v", len(rows), err)
	}
	visible, err := r.VisibleIDs(ctx, "w1", nil)
	if err != nil || len(visible) != len(want)+1 {
		t.Fatalf("visible=%v %v", visible, err)
	}
	ownerRows, err := r.ListByWorkspaceForUser(ctx, "w1", "bob")
	if err != nil {
		t.Fatal(err)
	}
	owned, err := r.ListFiltered(ctx, []Scope{{WorkspaceID: "w1", Owner: str("bob")}}, ListFilter{})
	if err != nil || !reflect.DeepEqual(sorted(ids(owned)), sorted(ids(ownerRows))) {
		t.Fatal("owner scope mismatch", err)
	}
	first, err := r.ListFiltered(ctx, scopes, ListFilter{Limit: u32(2)})
	if err != nil || len(first) != 2 {
		t.Fatal(err)
	}
	second, err := r.ListFiltered(ctx, scopes, ListFilter{Limit: u32(2), Before: str(storageTime(first[0].CreatedAt))})
	if err != nil || len(second) != 2 {
		t.Fatalf("paging=%d %v", len(second), err)
	}
	for _, f := range []ListFilter{{Limit: u32(0)}, {IDs: &[]string{}}} {
		rows, err := r.ListFiltered(ctx, scopes, f)
		if err != nil || len(rows) != 0 {
			t.Fatal("empty filter widened", err)
		}
	}
	if rows, err := r.ListFiltered(ctx, nil, ListFilter{}); err != nil || len(rows) != 0 {
		t.Fatal("empty scopes widened", err)
	}
	rows, err = r.ListFiltered(ctx, scopes, ListFilter{Source: str("none")})
	if err != nil || len(rows) != 4 {
		t.Fatalf("source none=%d %v", len(rows), err)
	}
	q, args := listQuery("EXPLAIN QUERY PLAN ", scopes, ListFilter{Archived: boolean(false), Foreground: boolean(true), WithSources: []string{"channel"}})
	plan, err := s.Reader.QueryContext(ctx, q, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer plan.Close()
	var details []string
	for plan.Next() {
		var id, parent, unused int
		var detail string
		if err := plan.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		details = append(details, detail)
	}
	if text := strings.Join(details, " | "); !strings.Contains(text, "idx_sessions_ws_arch_created_src") || strings.Contains(text, "TEMP B-TREE") {
		t.Fatal(text)
	}
}

func TestDormantRecoveryIsSetBasedAndPreservesActivity(t *testing.T) {
	r, s := setup(t)
	ctx := context.Background()
	old := "2000-01-01T00:00:00+00:00"
	types := []struct {
		name     string
		status   sessionmodel.Status
		provider *string
		kind     sessionmodel.Kind
		archived bool
	}{
		{"live", sessionmodel.Running, str("p1"), sessionmodel.Agent, false}, {"kept", sessionmodel.Working, str("p2"), sessionmodel.Agent, false}, {"dormant", sessionmodel.Reconnectable, str("p3"), sessionmodel.Agent, false}, {"exited", sessionmodel.Exited, str("p4"), sessionmodel.Agent, false}, {"shell", sessionmodel.Exited, nil, sessionmodel.Agent, false}, {"archived", sessionmodel.Running, str("p5"), sessionmodel.Agent, true}, {"connection", sessionmodel.Idle, nil, sessionmodel.Connection, false},
	}
	created := map[string]Session{}
	for _, tc := range types {
		in := input()
		in.Kind = tc.kind
		in.ProviderSessionID = tc.provider
		x := create(t, r, in)
		execute(t, s, "UPDATE sessions SET status=?,archived=?,last_active_at=? WHERE id=?", tc.status, tc.archived, old, x.ID)
		created[tc.name] = x
	}
	at := "2026-10-03T09:00:00+00:00"
	pass, err := r.MarkDormantExcept(ctx, []string{created["kept"].ID}, at)
	if err != nil {
		t.Fatal(err)
	}
	if len(pass.Suspended) != 2 || len(pass.Resumable) != 1 || pass.Resumable[0].ID != created["exited"].ID {
		t.Fatalf("pass=%+v", pass)
	}
	for _, tc := range types {
		x, err := r.Get(ctx, created[tc.name].ID)
		if err != nil {
			t.Fatal(err)
		}
		want := tc.status
		if tc.name == "live" || tc.name == "exited" || tc.name == "connection" {
			want = sessionmodel.Reconnectable
		}
		if x.Status != want || ordinaryYear(t, x.LastActiveAt) != 2000 {
			t.Fatalf("%s=%+v", tc.name, x)
		}
	}
	for _, row := range pass.Suspended {
		var m map[string]any
		if err := json.Unmarshal(row.Meta, &m); err != nil {
			t.Fatal(err)
		}
		stamp := m["suspended"].(map[string]any)
		if stamp["reason"] != "restart" || stamp["at"] != at {
			t.Fatal(m)
		}
	}
}

func TestTargetedQueriesUsageAndLifecycleCandidates(t *testing.T) {
	r, s := setup(t)
	ctx := context.Background()
	in := input()
	in.Title = "Mixed CASE"
	in.ProviderSessionID = str("p1")
	in.Meta = json.RawMessage(`{"source":"channel","browser":true,"agent_id":"a1"}`)
	x := create(t, r, in)
	execute(t, s, "UPDATE sessions SET status='idle',last_active_at=? WHERE id=?", "2000-01-01T00:00:00+00:00", x.ID)
	in2 := in
	in2.CreatedBy = "bob"
	in2.ProviderSessionID = str("p2")
	in2.CWD = "/scratch/child"
	working := create(t, r, in2)
	execute(t, s, "UPDATE sessions SET status='working',last_active_at=? WHERE id=?", "2000-01-01T00:00:00+00:00", working.ID)
	rows, err := r.ListIdleChannelSessions(ctx, time.Hour)
	if err != nil || len(rows) != 1 || rows[0].ID != x.ID {
		t.Fatalf("idle channel=%v %v", ids(rows), err)
	}
	rows, err = r.ListLiveByMeta(ctx, "w1", str("agent"), "agent_id", "a1")
	if err != nil || len(rows) != 2 {
		t.Fatalf("live metadata=%v %v", ids(rows), err)
	}
	cwds, err := r.BrowserSessionCWDs(ctx, []string{x.ID})
	if err != nil || !reflect.DeepEqual(cwds, []string{"/tmp"}) {
		t.Fatalf("browser cwds=%v %v", cwds, err)
	}
	cwds, err = r.OpenAgentTitles(ctx, "w1")
	if err != nil || len(cwds) != 2 || cwds[0] != "mixed case" {
		t.Fatalf("titles=%v %v", cwds, err)
	}
	count, err := r.CountByProvider(ctx, "w1", "claude")
	if err != nil || count != 2 {
		t.Fatal(count, err)
	}
	labels, err := r.ListUsageLabels(ctx)
	if err != nil || len(labels) != 2 || labels[0].Source == nil {
		t.Fatal(labels, err)
	}
	attrs, err := r.ListUsageAttribution(ctx)
	if err != nil || len(attrs) != 2 {
		t.Fatal(attrs, err)
	}
	candidates, err := r.ListTitleCandidates(ctx)
	if err != nil || len(candidates) != 2 {
		t.Fatalf("title candidates=%v %v", ids(candidates), err)
	}
	if err := r.MergeMeta(ctx, x.ID, json.RawMessage(`{"title_source":"user"}`)); err != nil {
		t.Fatal(err)
	}
	candidates, err = r.ListTitleCandidates(ctx)
	if err != nil || len(candidates) != 1 || candidates[0].ID != working.ID {
		t.Fatalf("settled title=%v %v", ids(candidates), err)
	}
	under, err := r.UnarchivedCWDsUnder(ctx, "/scratch")
	if err != nil || len(under) != 1 {
		t.Fatal(under, err)
	}
	if _, ok := under["/scratch/child"]; !ok {
		t.Fatal(under)
	}
	cutoff, err := chronotime.FromTime(time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	page, err := r.AutoArchiveCandidateIDs(ctx, cutoff, "", 0)
	if err != nil || len(page) != 1 {
		t.Fatalf("bounded candidates=%v %v", page, err)
	}
	if err := r.SetArchived(ctx, x.ID, true); err != nil {
		t.Fatal(err)
	}
	rows, err = r.ListArchivedChannelSessionsOlderThan(ctx, time.Hour)
	if err != nil || len(rows) != 1 || rows[0].ID != x.ID {
		t.Fatalf("archived channel=%v %v", ids(rows), err)
	}
	if err := r.UpdateStatusKeepActivity(ctx, x.ID, sessionmodel.Exited); err != nil {
		t.Fatal(err)
	}
	rows, err = r.ListPrunableAgentSessions(ctx)
	if err != nil || len(rows) != 1 || rows[0].ID != x.ID {
		t.Fatalf("prunable=%v %v", ids(rows), err)
	}
	rows, err = r.ListActiveSince(ctx, "w1", "2001-01-01T00:00:00+00:00")
	if err != nil || len(rows) != 0 {
		t.Fatalf("active=%v %v", ids(rows), err)
	}
	rows, err = r.ListAll(ctx)
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	rows, err = r.ListByWorkspace(ctx, "w1")
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
}

func TestReferencedFeatureValidationFailsClosedAndRunsBeforeWrites(t *testing.T) {
	r, s := setup(t)
	ctx := context.Background()
	for raw, detail := range map[string]string{`{"project_id":7}`: "project_id must be a nonempty project ID or null", `{"network_profile_id":" "}`: "network_profile_id must be a nonempty ID or null"} {
		in := input()
		in.Meta = json.RawMessage(raw)
		_, err := r.Create(ctx, in)
		checkError(t, err, core.Invalid, detail)
	}
	for _, raw := range []string{`{"project_id":"p"}`, `{"network_profile_id":"n"}`} {
		in := input()
		in.Meta = json.RawMessage(raw)
		if _, err := r.Create(ctx, in); err == nil {
			t.Fatal("missing feature resolver accepted reference")
		}
	}
	var calls []string
	r = New(s, Validators{ProjectContext: func(ctx context.Context, ws string, meta json.RawMessage) (*string, error) {
		calls = append(calls, "project")
		if ws != "w1" {
			t.Error(ws)
		}
		return str("context"), nil
	}, NetworkProfile: func(ctx context.Context, ws string, meta json.RawMessage) error {
		calls = append(calls, "network")
		return core.Error{Kind: core.Forbidden, Detail: "network profile belongs to another workspace"}
	}})
	in := input()
	in.Meta = json.RawMessage(`{"project_id":"p","network_profile_id":"n"}`)
	_, err := r.Create(ctx, in)
	checkError(t, err, core.Forbidden, "network profile belongs to another workspace")
	if !reflect.DeepEqual(calls, []string{"project", "network"}) {
		t.Fatal(calls)
	}
	rows, err := r.ListAll(ctx)
	if err != nil || len(rows) != 0 {
		t.Fatal("failed reference validation wrote row", err)
	}
}
