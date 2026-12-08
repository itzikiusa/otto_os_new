package designhall

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"otto/internal/core"
	"otto/internal/state"
)

const fixtureStamp = "2026-10-23T10:11:12.123456789Z"

func privateStore(t *testing.T) (*state.Store, *Store) {
	t.Helper()
	pool, err := featureTemplate.Clone(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	return pool, NewStore(pool)
}
func seedArtifact(t *testing.T, pool *state.Store, id, workspace string) {
	t.Helper()
	_, err := pool.Writer.ExecContext(context.Background(), `INSERT INTO design_artifacts(id,workspace_id,studio,format,mime,title,created_by,created_at,updated_at)VALUES(?,?,'frames','html','text/html','Private artifact','u1',?,?)`, id, workspace, fixtureStamp, fixtureStamp)
	if err != nil {
		t.Fatal(err)
	}
}
func execFixture(t *testing.T, pool *state.Store, query string, args ...any) {
	t.Helper()
	if _, err := pool.Writer.ExecContext(context.Background(), query, args...); err != nil {
		t.Fatal(err)
	}
}

func TestArtifactLookupIsOptionalAndWorkspaceComesFromRealRow(t *testing.T) {
	pool, store := privateStore(t)
	ctx := context.Background()
	a, err := store.GetArtifact(ctx, "missing")
	if err != nil || a != nil {
		t.Fatalf("missing must be optional: %#v %v", a, err)
	}
	_, err = store.RequireArtifact(ctx, "missing")
	var ce core.Error
	if !errors.As(err, &ce) || ce.Kind != core.NotFound || ce.Detail != "design artifact missing" {
		t.Fatalf("require missing: %v", err)
	}
	seedArtifact(t, pool, "A", "actual-workspace")
	a, err = store.GetArtifact(ctx, "A")
	if err != nil || a == nil {
		t.Fatal(a, err)
	}
	if a.ID != "A" || a.WorkspaceID != "actual-workspace" || a.ProjectID != nil || a.HeadVersionID != nil || a.HeadSeq != nil || a.ApprovedVersionID != nil {
		t.Fatalf("wrong source row: %#v", a)
	}
	if a.CreatedByName != nil || a.LastEditorID != nil || a.LastEditorName != nil || a.CreatedSessionTitle != nil || len(a.StoryIDs) != 0 || len(a.Tags) != 0 {
		t.Fatalf("wrong empty projection: %#v", a)
	}
	b, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	var wire map[string]json.RawMessage
	if err = json.Unmarshal(b, &wire); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"project_id", "head_version_id", "head_seq", "approved_version_id", "created_by_name", "last_editor_id", "last_editor_kind", "last_editor_name", "created_session_title", "source_kind", "source_id", "thumb_blob"} {
		if string(wire[key]) != "null" {
			t.Fatalf("%s must be null: %s", key, b)
		}
	}
	if string(wire["tags"]) != "[]" || string(wire["story_ids"]) != "[]" || string(wire["meta"]) != "{}" {
		t.Fatalf("source collection defaults: %s", b)
	}
	if string(wire["created_at"]) != `"2026-10-23T10:11:12.123456789Z"` {
		t.Fatalf("source JSON time: %s", b)
	}
}

func TestSourceReadProjectionCarriesResolvedPeopleStoriesAndSession(t *testing.T) {
	pool, store := privateStore(t)
	ctx := context.Background()
	execFixture(t, pool, `INSERT INTO users(id,username,password_hash,display_name,created_at)VALUES('u1','ada','fixture','Ada Lovelace',?),('u2','grace','fixture','',?)`, fixtureStamp, fixtureStamp)
	execFixture(t, pool, `INSERT INTO workspaces(id,name,root_path,created_at)VALUES('w1','Private','/owned-fixture',?)`, fixtureStamp)
	execFixture(t, pool, `INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at)VALUES('sess1','w1','agent','claude','Design the hero','idle','/owned-fixture','u1',?,?)`, fixtureStamp, fixtureStamp)
	seedArtifact(t, pool, "A", "w1")
	a, err := store.RequireArtifact(ctx, "A")
	if err != nil {
		t.Fatal(err)
	}
	if a.CreatedByName == nil || *a.CreatedByName != "Ada Lovelace" || a.LastEditorID != nil || a.LastEditorName != nil {
		t.Fatalf("creator before head: %#v", a)
	}
	execFixture(t, pool, `INSERT INTO design_versions(id,artifact_id,seq,blob_sha256,size_bytes,author_kind,author_id,created_at)VALUES('v1','A',2,'private-unread-blob-reference',4,'agent','u2',?)`, fixtureStamp)
	execFixture(t, pool, `UPDATE design_artifacts SET head_version_id='v1',created_session_id='sess1' WHERE id='A'`)
	for i, entry := range []struct{ id, rel string }{{"S2", "implements"}, {"S1", "implements"}, {"S1", "references"}} {
		execFixture(t, pool, `INSERT INTO design_links(id,src_artifact_id,dst_kind,dst_id,rel,origin,created_by,created_at)VALUES(?,'A','story',?,?,'explicit','u1',?)`, string(rune('a'+i)), entry.id, entry.rel, fixtureStamp)
	}
	a, err = store.RequireArtifact(ctx, "A")
	if err != nil {
		t.Fatal(err)
	}
	if a.HeadSeq == nil || *a.HeadSeq != 2 || a.LastEditorID == nil || *a.LastEditorID != "u2" || a.LastEditorKind == nil || *a.LastEditorKind != "agent" || a.LastEditorName == nil || *a.LastEditorName != "grace" {
		t.Fatalf("head editor: %#v", a)
	}
	if strings.Join(a.StoryIDs, ",") != "S1,S2" || a.CreatedSessionTitle == nil || *a.CreatedSessionTitle != "Design the hero" {
		t.Fatalf("story/session enrichments: %#v", a)
	}
	execFixture(t, pool, `UPDATE design_versions SET author_kind='system',author_id='import' WHERE id='v1'`)
	execFixture(t, pool, `UPDATE design_artifacts SET created_session_id='gone' WHERE id='A'`)
	a, err = store.RequireArtifact(ctx, "A")
	if err != nil {
		t.Fatal(err)
	}
	if a.LastEditorName != nil || a.CreatedSessionTitle != nil {
		t.Fatalf("unknown system author/deleted session must be null: %#v", a)
	}
}

func TestSourceColumnFallbackIsTypedAndTimestampsStayStrict(t *testing.T) {
	pool, store := privateStore(t)
	ctx := context.Background()
	seedArtifact(t, pool, "A", "w1")
	for _, raw := range []string{`not JSON`, `["valid",null]`, `["valid",4]`, `{"tag":true}`, `["\ud800"]`} {
		execFixture(t, pool, `UPDATE design_artifacts SET tags_json=?,meta_json=? WHERE id='A'`, raw, `{"broken":`)
		a, err := store.RequireArtifact(ctx, "A")
		if err != nil {
			t.Fatal(err)
		}
		if len(a.Tags) != 0 || a.Tags == nil || string(a.Meta) != "{}" {
			t.Fatalf("whole-column source fallback for %q: %#v", raw, a)
		}
	}
	for _, raw := range []string{`null`, `[1,"x"]`, `false`} {
		execFixture(t, pool, `UPDATE design_artifacts SET meta_json=? WHERE id='A'`, raw)
		a, err := store.RequireArtifact(ctx, "A")
		if err != nil || string(a.Meta) != raw {
			t.Fatalf("valid generic JSON value %s lost: %#v %v", raw, a, err)
		}
	}
	execFixture(t, pool, `UPDATE design_artifacts SET created_at='2016-12-31t23:59:60+00:00' WHERE id='A'`)
	a, err := store.RequireArtifact(ctx, "A")
	if err != nil || !a.CreatedAt.LeapSecond() {
		t.Fatalf("strict source accepts lowercase/leap: %#v %v", a, err)
	}
	execFixture(t, pool, `UPDATE design_artifacts SET created_at='2026-10-23 10:11:12Z' WHERE id='A'`)
	// Pinned chrono format/parse.rs:190 explicitly permits the space separator.
	if _, err = store.RequireArtifact(ctx, "A"); err != nil {
		t.Fatalf("source RFC3339 space separator: %v", err)
	}
	execFixture(t, pool, `UPDATE design_artifacts SET created_at='2026-10-23T1:11:12Z' WHERE id='A'`)
	_, err = store.GetArtifact(ctx, "A")
	var ce core.Error
	if !errors.As(err, &ce) || ce.Kind != core.Internal || !strings.Contains(ce.Detail, "bad timestamp '") {
		t.Fatalf("SQL timestamp must not use relaxed Serde parser: %v", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	missing, err := store.GetArtifact(cancelled, "A")
	if missing != nil || err == nil {
		t.Fatalf("cancelled actual query must not fabricate a missing row: %#v %v", missing, err)
	}
}
