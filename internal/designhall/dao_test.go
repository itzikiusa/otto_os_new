package designhall

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"

	"otto/internal/chronotime"
	"otto/internal/core"
)

func str(s string) *string { return &s }
func eq(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}
func errKind(t *testing.T, err error, kind core.Kind) {
	t.Helper()
	var e core.Error
	if !errors.As(err, &e) || e.Kind != kind {
		t.Fatalf("got %v, want %v", err, kind)
	}
}
func sourceArtifact(id, ws string) NewArtifactRow {
	return NewArtifactRow{ID: id, WorkspaceID: ws, Studio: "frames", Format: "html", Mime: "text/html", Title: "Artifact " + id, Status: "draft", Tags: []string{"hero"}, Meta: json.RawMessage(`{}`), CreatedBy: "u1", CreatedByKind: "user"}
}
func sourceVersion(aid, sha string) NewVersion {
	return NewVersion{ArtifactID: aid, BlobSHA256: sha, SizeBytes: 3, Kind: "autosave", Branch: "main", AuthorKind: "user", AuthorID: "u1", Provenance: json.RawMessage(`{}`)}
}
func insert(t *testing.T, s *Store, a NewArtifactRow) {
	t.Helper()
	if e := s.InsertArtifact(context.Background(), a); e != nil {
		t.Fatal(e)
	}
}
func commit(t *testing.T, s *Store, v NewVersion, base *string) DesignVersion {
	t.Helper()
	out, e := s.CommitVersion(context.Background(), v, base)
	if e != nil {
		t.Fatal(e)
	}
	return out
}
func required(t *testing.T, s *Store, id string) DesignArtifact {
	t.Helper()
	a, e := s.RequireArtifact(context.Background(), id)
	if e != nil {
		t.Fatal(e)
	}
	return a
}

func TestSourceDeleteProjectRefusesFilingAndReportsMissing(t *testing.T) {
	_, s := privateStore(t)
	ctx := context.Background()
	newProject := func() DesignProject {
		p, e := s.CreateProject(ctx, NewProject{WorkspaceID: "w", Name: "P", Meta: json.RawMessage(`{}`), CreatedBy: "u1"})
		if e != nil {
			t.Fatal(e)
		}
		return p
	}
	filing := newProject()
	a := sourceArtifact("A", "w")
	a.ProjectID = &filing.ID
	insert(t, s, a)
	errKind(t, s.DeleteProject(ctx, filing.ID), core.Conflict)
	p, e := s.GetProject(ctx, filing.ID)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, p != nil, true)
	empty := newProject()
	if e = s.DeleteProject(ctx, empty.ID); e != nil {
		t.Fatal(e)
	}
	p, e = s.GetProject(ctx, empty.ID)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, p == nil, true)
	errKind(t, s.DeleteProject(ctx, empty.ID), core.NotFound)
}
func TestSourceCommitMovesHeadAndGuardsBaseVersion(t *testing.T) {
	_, s := privateStore(t)
	ctx := context.Background()
	insert(t, s, sourceArtifact("A", "w1"))
	v1 := commit(t, s, sourceVersion("A", "s1"), str(""))
	eq(t, v1.Seq, int64(1))
	eq(t, v1.ParentVersionID, (*string)(nil))
	v2 := commit(t, s, sourceVersion("A", "s2"), &v1.ID)
	eq(t, v2.Seq, int64(2))
	eq(t, v2.ParentVersionID, &v1.ID)
	a := required(t, s, "A")
	eq(t, a.HeadVersionID, &v2.ID)
	eq(t, a.HeadSeq, func() *int64 { v := int64(2); return &v }())
	_, e := s.CommitVersion(ctx, sourceVersion("A", "s3"), &v1.ID)
	errKind(t, e, core.Conflict)
	eq(t, required(t, s, "A").HeadVersionID, &v2.ID)
	v3 := commit(t, s, sourceVersion("A", "s3"), nil)
	eq(t, v3.Seq, int64(3))
	_, e = s.CommitVersion(ctx, sourceVersion("nope", "s1"), nil)
	errKind(t, e, core.NotFound)
	listed, e := s.ListVersions(ctx, "A", nil, 0, 0)
	if e != nil {
		t.Fatal(e)
	}
	seq := []int64{}
	for _, v := range listed {
		seq = append(seq, v.Seq)
	}
	eq(t, seq, []int64{3, 2, 1})
	got, e := s.GetVersionBySeq(ctx, "A", 2)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, got.ID, v2.ID)
}
func TestSourceSourceKeyUniqueForIdempotentImport(t *testing.T) {
	_, s := privateStore(t)
	ctx := context.Background()
	a := sourceArtifact("A", "w1")
	a.SourceKind = str("canvas_scene")
	a.SourceID = str("sc1")
	insert(t, s, a)
	b := sourceArtifact("B", "w1")
	b.SourceKind = str("canvas_scene")
	b.SourceID = str("sc1")
	errKind(t, s.InsertArtifact(ctx, b), core.Conflict)
	idx, e := s.SourceIndex(ctx)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, len(idx), 1)
	got, e := s.FindBySource(ctx, "canvas_scene", "sc1")
	if e != nil {
		t.Fatal(e)
	}
	eq(t, got.ID, "A")
}
func TestSourceArtifactsAndVersionsCarryResolvedPeople(t *testing.T) {
	pool, s := privateStore(t)
	ctx := context.Background()
	execFixture(t, pool, `INSERT INTO users(id,username,password_hash,display_name,created_at)VALUES('u1','ada','x','Ada Lovelace',?),('u2','grace','x','',?)`, fixtureStamp, fixtureStamp)
	insert(t, s, sourceArtifact("A", "w1"))
	a := required(t, s, "A")
	eq(t, a.CreatedByName, str("Ada Lovelace"))
	eq(t, a.LastEditorID, (*string)(nil))
	eq(t, a.LastEditorName, (*string)(nil))
	v1 := commit(t, s, sourceVersion("A", "s1"), nil)
	eq(t, v1.AuthorName, str("Ada Lovelace"))
	byGrace := sourceVersion("A", "s2")
	byGrace.AuthorID = "u2"
	byGrace.AuthorKind = "agent"
	v2 := commit(t, s, byGrace, nil)
	eq(t, v2.AuthorName, str("grace"))
	a = required(t, s, "A")
	eq(t, a.LastEditorID, str("u2"))
	eq(t, a.LastEditorKind, str("agent"))
	eq(t, a.LastEditorName, str("grace"))
	listed, e := s.ListArtifacts(ctx, ArtifactFilter{})
	if e != nil {
		t.Fatal(e)
	}
	eq(t, listed[0].LastEditorName, str("grace"))
	eq(t, listed[0].CreatedByName, str("Ada Lovelace"))
	sys := sourceVersion("A", "s3")
	sys.AuthorID = "import"
	sys.AuthorKind = "system"
	commit(t, s, sys, nil)
	vs, e := s.ListVersions(ctx, "A", nil, 0, 0)
	if e != nil {
		t.Fatal(e)
	}
	names := []*string{}
	for _, v := range vs {
		names = append(names, v.AuthorName)
	}
	eq(t, names, []*string{nil, str("grace"), str("Ada Lovelace")})
	got, e := s.GetVersion(ctx, v1.ID)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, got.AuthorName, str("Ada Lovelace"))
	eq(t, s.UserDisplayName(ctx, "nobody"), (*string)(nil))
}
func TestSourceRowsCarryStoryIDsAndPageByCursor(t *testing.T) {
	pool, s := privateStore(t)
	ctx := context.Background()
	for _, id := range []string{"A", "B", "C", "D", "E"} {
		insert(t, s, sourceArtifact(id, "w1"))
	}
	// Link insertion itself is outside this slice: seed the exact source rows
	// so the artifact DAO's actual projection/filter runs against real SQL.
	for i, l := range []struct{ id, rel string }{{"S2", "implements"}, {"S1", "implements"}, {"S1", "references"}} {
		execFixture(t, pool, `INSERT INTO design_links(id,src_artifact_id,dst_kind,dst_id,rel,origin,created_by,created_at)VALUES(?,'A','story',?,?,'explicit','u1',?)`, string(rune('a'+i)), l.id, l.rel, fixtureStamp)
	}
	a := required(t, s, "A")
	eq(t, a.StoryIDs, []string{"S1", "S2"})
	ids, e := s.StoryIDsFor(ctx, "A")
	if e != nil {
		t.Fatal(e)
	}
	sort.Strings(ids)
	eq(t, ids, []string{"S1", "S2"})
	eq(t, len(required(t, s, "B").StoryIDs), 0)
	byStory, e := s.ListArtifacts(ctx, ArtifactFilter{StoryID: str("S1")})
	if e != nil {
		t.Fatal(e)
	}
	eq(t, len(byStory), 1)
	eq(t, len(byStory[0].StoryIDs), 2)
	seen := []string{}
	filter := ArtifactFilter{Limit: 2}
	for {
		page, e := s.ListArtifacts(ctx, filter)
		if e != nil {
			t.Fatal(e)
		}
		for _, a := range page {
			seen = append(seen, a.ID)
		}
		if int64(len(page)) < filter.EffectiveLimit() {
			break
		}
		last := page[len(page)-1]
		raw, _ := json.Marshal(last.UpdatedAt)
		var date string
		_ = json.Unmarshal(raw, &date)
		c1, e := ParseCursor(date + "|" + last.ID)
		if e != nil {
			t.Fatal(e)
		}
		c2, e := ParseCursor(ArtifactCursor(last))
		if e != nil {
			t.Fatal(e)
		}
		eq(t, c1, c2)
		filter.Cursor = &c1
	}
	sorted := append([]string(nil), seen...)
	sort.Strings(sorted)
	unique := []string{}
	for _, id := range sorted {
		if len(unique) == 0 || unique[len(unique)-1] != id {
			unique = append(unique, id)
		}
	}
	eq(t, unique, []string{"A", "B", "C", "D", "E"})
	eq(t, len(seen), 5)
	_, e = ParseCursor("nope")
	eq(t, e != nil, true)
	_, e = ParseCursor("2026-01-01T00:00:00Z|")
	eq(t, e != nil, true)
}
func TestSourceArtifactsCarryCreatingSessionTitle(t *testing.T) {
	pool, s := privateStore(t)
	ctx := context.Background()
	execFixture(t, pool, `INSERT INTO users(id,username,password_hash,created_at)VALUES('u1','ada','x',?)`, fixtureStamp)
	execFixture(t, pool, `INSERT INTO workspaces(id,name,root_path,created_at)VALUES('w1','W','/private/w',?)`, fixtureStamp)
	execFixture(t, pool, `INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at)VALUES('sess1','w1','agent','claude','Design the hero','idle','/private/w','u1',?,?)`, fixtureStamp, fixtureStamp)
	a := sourceArtifact("A", "w1")
	a.CreatedSessionID = str("sess1")
	insert(t, s, a)
	b := sourceArtifact("B", "w1")
	b.CreatedSessionID = str("gone")
	insert(t, s, b)
	insert(t, s, sourceArtifact("C", "w1"))
	got, e := s.ArtifactsByIDs(ctx, []string{"A", "B", "C"})
	if e != nil {
		t.Fatal(e)
	}
	title := func(id string) *string {
		for _, a := range got {
			if a.ID == id {
				return a.CreatedSessionTitle
			}
		}
		t.Fatal("missing artifact", id)
		return nil
	}
	eq(t, title("A"), str("Design the hero"))
	eq(t, title("B"), (*string)(nil))
	eq(t, title("C"), (*string)(nil))
}

func TestDAOConcurrencyBranchesMetadataAndSourceStorageSemantics(t *testing.T) {
	pool, s := privateStore(t)
	ctx := context.Background()
	insert(t, s, sourceArtifact("A", "w1"))
	base := commit(t, s, sourceVersion("A", "base"), str(""))
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, sha := range []string{"one", "two"} {
		wg.Add(1)
		go func(sha string) {
			defer wg.Done()
			_, e := s.CommitVersion(ctx, sourceVersion("A", sha), &base.ID)
			errs <- e
		}(sha)
	}
	wg.Wait()
	close(errs)
	ok, conflict := 0, 0
	for e := range errs {
		if e == nil {
			ok++
		} else {
			var ce core.Error
			if errors.As(e, &ce) && ce.Kind == core.Conflict {
				conflict++
			} else {
				t.Fatal(e)
			}
		}
	}
	eq(t, ok, 1)
	eq(t, conflict, 1)
	a := required(t, s, "A")
	head := *a.HeadVersionID
	before := a.UpdatedAt
	side := sourceVersion("A", "hash-only-no-content-claim")
	side.Branch = "variant/%_run/0"
	v, e := s.InsertSideVersion(ctx, side, &head)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, v.Seq, int64(3))
	eq(t, required(t, s, "A").HeadVersionID, &head)
	eq(t, required(t, s, "A").UpdatedAt, before)
	prefix, e := s.VersionsOnBranchPrefix(ctx, "A", "variant/%_")
	if e != nil {
		t.Fatal(e)
	}
	eq(t, len(prefix), 1)
	eq(t, prefix[0].ID, v.ID)
	errKind(t, s.SetApproved(ctx, "A", "missing", "approved"), core.Conflict)
	if e = s.SetApproved(ctx, "A", v.ID, "approved"); e != nil {
		t.Fatal(e)
	}
	thumbBefore := required(t, s, "A").UpdatedAt
	if e = s.SetThumbBlob(ctx, "A", "thumbnail-reference-only"); e != nil {
		t.Fatal(e)
	}
	eq(t, required(t, s, "A").UpdatedAt, thumbBefore)
	changed := required(t, s, "A")
	changed.Title = "Metadata only"
	changed.WorkspaceID = "must-not-write"
	changed.Format = "must-not-write"
	changed.Meta = json.RawMessage(`null`)
	out, e := s.WriteArtifactMeta(ctx, changed)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, out.WorkspaceID, "w1")
	eq(t, out.Format, "html")
	eq(t, string(out.Meta), "null")
	var stamp string
	if e = pool.Reader.QueryRowContext(ctx, `SELECT created_at FROM design_artifacts WHERE id='A'`).Scan(&stamp); e != nil {
		t.Fatal(e)
	}
	eq(t, strings.HasSuffix(stamp, "Z"), true)
	eq(t, len(strings.Split(strings.TrimSuffix(stamp, "Z"), ".")[1]), 9)
	empty := []string{}
	rows, e := s.ListArtifacts(ctx, ArtifactFilter{Workspaces: &empty})
	if e != nil {
		t.Fatal(e)
	}
	eq(t, len(rows), 0)
	leap, e := chronotime.ParseRFC3339("2016-12-31t23:59:60.123+00:00")
	if e != nil {
		t.Fatal(e)
	}
	eq(t, Stamp(leap), "2016-12-31T23:59:60.123000000Z")
}
