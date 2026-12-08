package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/retention"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func fixture(t *testing.T) (*Repository, *state.Store) {
	t.Helper()
	s, e := state.Open(context.Background(), filepath.Join(t.TempDir(), "state.sqlite"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	return New(s), s
}
func ptr[T any](v T) *T            { return &v }
func at(sec int64) chronotime.Time { v, _ := chronotime.FromUnix(sec, 0); return v }
func create(t *testing.T, r *Repository, now chronotime.Time) DocFull {
	t.Helper()
	d, e := r.CreateAt(context.Background(), "ws1", "u1", NewDoc{Name: "brands.sql", Content: ptr("select 1")}, now)
	if e != nil {
		t.Fatal(e)
	}
	return d
}
func failKind(t *testing.T, e error, k core.Kind) {
	t.Helper()
	var x core.Error
	if !errors.As(e, &x) || x.Kind != k {
		t.Fatalf("error=%v want kind%d", e, k)
	}
}
func TestSourceAutosaveBurstRetainsNewestAndCollectsOnlyUnreferencedBlobs(t *testing.T) {
	r, s := fixture(t)
	ctx := context.Background()
	d := create(t, r, at(1000))
	for i, sec := range []int64{1, 10, 30, 59} {
		v, e := r.UpdateAt(ctx, "ws1", "u1", d.ID, Patch{Content: ptr(fmt.Sprintf("v%d", i))}, at(1000+sec))
		if e != nil || v.Rev != 2 {
			t.Fatal(v, e)
		}
	}
	revs, e := r.ListRevisions(ctx, "ws1", "u1", d.ID, 100, nil)
	if e != nil || len(revs) != 2 || revs[0].Saves != 4 {
		t.Fatal(revs, e)
	}
	old, e := r.GetRevision(ctx, "ws1", "u1", d.ID, 2)
	if e != nil || old.Content != "v3" {
		t.Fatal(old, e)
	}
	v, e := r.UpdateAt(ctx, "ws1", "u1", d.ID, Patch{Content: ptr("v4")}, at(1070))
	if e != nil || v.Rev != 3 {
		t.Fatal(v, e)
	}
	full, e := r.Get(ctx, "ws1", "u1", d.ID)
	if e != nil || full.Content != "v4" {
		t.Fatal(full, e)
	}
	var n int
	s.Reader.QueryRow("SELECT COUNT(*) FROM workbench_blobs").Scan(&n)
	if n != 3 {
		t.Fatal(n)
	}
}
func TestSourceBurstUsesStrictSixtySecondBoundary(t *testing.T) {
	r, _ := fixture(t)
	ctx := context.Background()
	d := create(t, r, at(1000))
	for i, sec := range []int64{1, 60, 61} {
		v, e := r.UpdateAt(ctx, "ws1", "u1", d.ID, Patch{Content: ptr(fmt.Sprint(i))}, at(1000+sec))
		want := int64(2)
		if sec == 61 {
			want = 3
		}
		if e != nil || v.Rev != want {
			t.Fatal(v, e, want)
		}
	}
}
func TestSourceStaleHashAndCheckpointSeal(t *testing.T) {
	r, _ := fixture(t)
	ctx := context.Background()
	d := create(t, r, at(1000))
	a, e := r.UpdateAt(ctx, "ws1", "u1", d.ID, Patch{Content: ptr("a")}, at(1001))
	if e != nil {
		t.Fatal(e)
	}
	b, e := r.UpdateAt(ctx, "ws1", "u1", d.ID, Patch{Content: ptr("b")}, at(1002))
	if e != nil || a.Rev != b.Rev {
		t.Fatal(a, b, e)
	}
	_, e = r.UpdateAt(ctx, "ws1", "u1", d.ID, Patch{Content: ptr("stale"), IfHash: &a.ContentHash}, at(1003))
	failKind(t, e, core.Conflict)
	cur, _ := r.Get(ctx, "ws1", "u1", d.ID)
	if cur.Content != "b" {
		t.Fatal(cur)
	}
	v, e := r.UpdateAt(ctx, "ws1", "u1", d.ID, Patch{Content: ptr("b"), Checkpoint: true}, at(1004))
	if e != nil || v.Rev != 2 {
		t.Fatal(v, e)
	}
	rev, _ := r.ListRevisions(ctx, "ws1", "u1", d.ID, 100, nil)
	if rev[0].Kind != "checkpoint" {
		t.Fatal(rev)
	}
	v, e = r.UpdateAt(ctx, "ws1", "u1", d.ID, Patch{Content: ptr("c")}, at(1005))
	if e != nil || v.Rev != 3 {
		t.Fatal(v, e)
	}
	v, e = r.UpdateAt(ctx, "ws1", "u1", d.ID, Patch{Name: ptr("new"), Pinned: ptr(true), IfHash: ptr("ignored")}, at(1006))
	if e != nil || v.Rev != 3 || v.Name != "new" || !v.Pinned {
		t.Fatal(v, e)
	}
}
func TestSourceOwnerGlobalVisibilityAndWorkspaceAdoption(t *testing.T) {
	r, _ := fixture(t)
	ctx := context.Background()
	d := create(t, r, at(1000))
	_, e := r.Get(ctx, "ws2", "u1", d.ID)
	failKind(t, e, core.NotFound)
	g, e := r.UpdateAt(ctx, "ws1", "u1", d.ID, Patch{Scope: ptr("global")}, at(1001))
	if e != nil || g.Scope != "global" || g.Rev != 1 {
		t.Fatal(g, e)
	}
	other, e := r.List(ctx, "ws2", "u1", false)
	if e != nil || len(other) != 1 {
		t.Fatal(other, e)
	}
	_, e = r.Get(ctx, "ws2", "u2", d.ID)
	failKind(t, e, core.NotFound)
	find, e := r.FindByName(ctx, "ws2", "u1", "brands.sql")
	if e != nil || find == nil {
		t.Fatal(find, e)
	}
	m, e := r.UpdateAt(ctx, "ws2", "u1", d.ID, Patch{Scope: ptr("workspace")}, at(1002))
	if e != nil || m.WorkspaceID != "ws2" || m.Rev != 1 {
		t.Fatal(m, e)
	}
	_, e = r.Get(ctx, "ws1", "u1", d.ID)
	failKind(t, e, core.NotFound)
	_, e = r.UpdateAt(ctx, "ws2", "u1", d.ID, Patch{Scope: ptr("bad")}, at(1003))
	failKind(t, e, core.Invalid)
}
func TestSourceTrashRestorePurgeAndSharedBlobRetention(t *testing.T) {
	r, s := fixture(t)
	ctx := context.Background()
	a := create(t, r, at(1000))
	b := create(t, r, at(1000))
	e := r.Purge(ctx, "ws1", "u1", a.ID)
	failKind(t, e, core.Conflict)
	v, e := r.Trash(ctx, "ws1", "u1", a.ID)
	if e != nil || v.DeletedAt == nil {
		t.Fatal(v, e)
	}
	_, e = r.Update(ctx, "ws1", "u1", a.ID, Patch{Content: ptr("no")})
	failKind(t, e, core.Conflict)
	rev, e := r.ListRevisions(ctx, "ws1", "u1", a.ID, 100, nil)
	if e != nil || len(rev) != 1 {
		t.Fatal(rev, e)
	}
	v, e = r.Restore(ctx, "ws1", "u1", a.ID)
	if e != nil || v.DeletedAt != nil {
		t.Fatal(v, e)
	}
	r.Trash(ctx, "ws1", "u1", a.ID)
	if e = r.Purge(ctx, "ws1", "u1", a.ID); e != nil {
		t.Fatal(e)
	}
	got, e := r.Get(ctx, "ws1", "u1", b.ID)
	if e != nil || got.Content != "select 1" {
		t.Fatal(got, e)
	}
	r.Trash(ctx, "ws1", "u1", b.ID)
	r.Purge(ctx, "ws1", "u1", b.ID)
	for _, table := range []string{"workbench_docs", "workbench_revisions", "workbench_blobs"} {
		var n int
		s.Reader.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n)
		if n != 0 {
			t.Fatal(table, n)
		}
	}
}
func TestSourceRestoreAlwaysAppendsAndRevisionPaging(t *testing.T) {
	r, s := fixture(t)
	ctx := context.Background()
	d := create(t, r, at(1000))
	_, e := s.Writer.Exec(`WITH RECURSIVE seq(n) AS (SELECT 2 UNION ALL SELECT n+1 FROM seq WHERE n<205) INSERT INTO workbench_revisions(doc_id,seq,kind,content_hash,size,created_at,updated_at,saves) SELECT r.doc_id,seq.n,'checkpoint',r.content_hash,r.size,r.created_at,r.updated_at,1 FROM seq CROSS JOIN workbench_revisions r WHERE r.doc_id=? AND r.seq=1`, d.ID)
	if e != nil {
		t.Fatal(e)
	}
	s.Writer.Exec("UPDATE workbench_docs SET rev=205 WHERE id=?", d.ID)
	revs, e := r.ListRevisions(ctx, "ws1", "u1", d.ID, 7, ptr(int64(206)))
	if e != nil || len(revs) != 7 || revs[0].Seq != 205 || revs[6].Seq != 199 {
		t.Fatal(revs, e)
	}
	max, _ := r.ListRevisions(ctx, "ws1", "u1", d.ID, 999999, nil)
	if len(max) != 200 {
		t.Fatal(len(max))
	}
	last, _ := r.ListRevisions(ctx, "ws1", "u1", d.ID, 7, ptr(int64(2)))
	if len(last) != 1 || last[0].Seq != 1 {
		t.Fatal(last)
	}
	v, e := r.RestoreRevision(ctx, "ws1", "u1", d.ID, 1)
	if e != nil || v.Rev != 206 || v.Content != "select 1" {
		t.Fatal(v, e)
	}
	latest, _ := r.GetRevision(ctx, "ws1", "u1", d.ID, 206)
	if latest.Kind != "restore" || latest.RestoredFrom == nil || *latest.RestoredFrom != 1 {
		t.Fatal(latest)
	}
}
func TestSourceConcurrentAutosavesSerializeContiguousRevisions(t *testing.T) {
	r, _ := fixture(t)
	ctx := context.Background()
	d := create(t, r, chronotime.Now())
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, e := r.Update(ctx, "ws1", "u1", d.ID, Patch{Content: ptr(fmt.Sprintf("write %d", i)), Checkpoint: i%2 == 0})
			errs <- e
		}(i)
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
	revs, e := r.ListRevisions(ctx, "ws1", "u1", d.ID, 100, nil)
	if e != nil {
		t.Fatal(e)
	}
	checkpoints := 0
	for i, v := range revs {
		if v.Seq != int64(len(revs)-i) {
			t.Fatal(revs)
		}
		if v.Kind == "checkpoint" {
			checkpoints++
		}
	}
	if checkpoints < 8 {
		t.Fatal(checkpoints)
	}
	full, _ := r.Get(ctx, "ws1", "u1", d.ID)
	if !strings.HasPrefix(full.Content, "write ") || full.ContentHash != revs[0].ContentHash {
		t.Fatal(full)
	}
}
func TestSourceValidationAndAssetOwnership(t *testing.T) {
	r, _ := fixture(t)
	ctx := context.Background()
	for _, n := range []NewDoc{{Name: " "}, {Name: strings.Repeat("é", 201)}, {Name: "x", Language: ptr("bad language")}, {Name: "x", Folder: ptr("a/../b")}, {Name: "x", Scope: ptr("team")}, {Name: "x", Content: ptr(strings.Repeat("x", MaxContentBytes+1))}} {
		_, e := r.Create(ctx, "w", "u", n)
		failKind(t, e, core.Invalid)
	}
	d, e := r.Create(ctx, "w", "u", NewDoc{Name: " x ", Folder: ptr("/folder/"), Tags: &[]string{" x ", "", " y "}, Language: ptr("SQL")})
	if e != nil || d.Name != "x" || d.Language != "sql" || d.Folder != "folder" || strings.Join(d.Tags, ",") != "x,y" {
		t.Fatal(d, e)
	}
	a, e := r.PutAsset(ctx, "w", "u", "image/png", []byte("same"))
	if e != nil {
		t.Fatal(e)
	}
	b, e := r.PutAsset(ctx, "w", "u", "other", []byte("same"))
	if e != nil || b.ID != a.ID || b.Mime != "image/png" {
		t.Fatal(a, b, e)
	}
	meta, body, e := r.GetAsset(ctx, "other-workspace", "u", a.ID)
	if e != nil || meta.ID != a.ID || string(body) != "same" {
		t.Fatal(meta, string(body), e)
	}
	_, _, e = r.GetAsset(ctx, "w", "other-owner", a.ID)
	failKind(t, e, core.NotFound)
	_, e = r.PutAsset(ctx, "w", "u", "image/png", nil)
	failKind(t, e, core.Invalid)
}
func TestSourceDiffMinimalNumberedRustLinesAndBoundedFallback(t *testing.T) {
	d := LineDiff("a\nb\nc\nd", "a\nx\nc\nd\ne")
	var ops []string
	for _, v := range d {
		ops = append(ops, v.Op+":"+v.Text)
	}
	if strings.Join(ops, "|") != "eq:a|del:b|add:x|eq:c|eq:d|add:e" || d[2].NewLine == nil || *d[2].NewLine != 2 || d[1].OldLine == nil || *d[1].OldLine != 2 {
		t.Fatal(d)
	}
	if len(LineDiff("x\r\n", "x\n")) != 1 {
		t.Fatal("CRLF")
	}
	d = LineDiff(strings.Repeat("a\n", 20001), strings.Repeat("b\n", 20001))
	if len(d) != 40002 {
		t.Fatal(len(d))
	}
	raw, e := json.Marshal(DocFull{Doc: Doc{ID: "x", Tags: []string{}}, Content: "c"})
	if e != nil || !strings.Contains(string(raw), `"id":"x"`) || strings.Contains(string(raw), `"Doc"`) {
		t.Fatal(string(raw), e)
	}
}
func TestSourceBlobsAndCreationSurviveCloseRestart(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "state.sqlite")
	s, e := state.Open(context.Background(), p)
	if e != nil {
		t.Fatal(e)
	}
	r := New(s)
	d := create(t, r, chronotime.Now())
	s.Close()
	s, e = state.Open(context.Background(), p)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	d2, e := New(s).Get(context.Background(), "ws1", "u1", d.ID)
	if e != nil || d2.Content != d.Content {
		t.Fatal(d2, e)
	}
	_ = time.Second
}

func TestSourceRetentionNeverTouchesAncientWorkbenchHistory(t *testing.T) {
	r, s := fixture(t)
	ctx := context.Background()
	d := create(t, r, at(1))
	_, e := r.UpdateAt(ctx, "ws1", "u1", d.ID, Patch{Content: ptr("old")}, at(301))
	if e != nil {
		t.Fatal(e)
	}
	policy := retention.DefaultPolicy()
	policy.Enabled = true
	if _, e = retention.New(s).Prune(ctx, policy); e != nil {
		t.Fatal(e)
	}
	rs, e := r.ListRevisions(ctx, "ws1", "u1", d.ID, 100, nil)
	if e != nil || len(rs) != 2 {
		t.Fatal(rs, e)
	}
	for _, seq := range []int64{1, 2} {
		if _, e = r.GetRevision(ctx, "ws1", "u1", d.ID, seq); e != nil {
			t.Fatal(e)
		}
	}
}
func TestSourceCheckpointForcesNewRevisionAndNoopMetadataDoesNot(t *testing.T) {
	r, _ := fixture(t)
	ctx := context.Background()
	d := create(t, r, at(1000))
	a, e := r.UpdateAt(ctx, "ws1", "u1", d.ID, Patch{Content: ptr("two")}, at(1001))
	if e != nil || a.Rev != 2 {
		t.Fatal(a, e)
	}
	b, e := r.UpdateAt(ctx, "ws1", "u1", d.ID, Patch{Content: ptr("three"), Checkpoint: true}, at(1002))
	if e != nil || b.Rev != 3 {
		t.Fatal(b, e)
	}
	b, e = r.UpdateAt(ctx, "ws1", "u1", d.ID, Patch{Content: ptr("three")}, at(1003))
	if e != nil || b.Rev != 3 {
		t.Fatal(b, e)
	}
	b, e = r.UpdateAt(ctx, "ws1", "u1", d.ID, Patch{Name: ptr("renamed")}, at(1004))
	if e != nil || b.Rev != 3 || b.Name != "renamed" {
		t.Fatal(b, e)
	}
	rs, e := r.ListRevisions(ctx, "ws1", "u1", d.ID, 100, nil)
	if e != nil || len(rs) != 3 || rs[0].Kind != "checkpoint" || rs[0].Saves != 1 {
		t.Fatal(rs, e)
	}
}
func TestSourceDiffReconstructsInterleavedBothSidesAndEmpty(t *testing.T) {
	for _, c := range []struct{ old, next string }{{"1\n2\n3\n4\n5\n6", "1\n3\n4\nX\n6\n7"}, {"", "x\ny"}, {"same\n", "same\n"}, {"x\ny", ""}} {
		lines := LineDiff(c.old, c.next)
		old, next := []string{}, []string{}
		for _, l := range lines {
			if l.Op != "add" {
				old = append(old, l.Text)
			}
			if l.Op != "del" {
				next = append(next, l.Text)
			}
		}
		if strings.Join(old, "\n") != strings.Join(rustLines(c.old), "\n") || strings.Join(next, "\n") != strings.Join(rustLines(c.next), "\n") {
			t.Fatal(c, lines)
		}
	}
}
