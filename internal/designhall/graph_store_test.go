package designhall

import (
	"context"
	"encoding/json"
	"sort"
	"sync"
	"testing"

	"otto/internal/core"
)

func sourceLink(src, dst, rel, origin string) NewLink {
	return NewLink{SrcArtifactID: src, DstKind: "artifact", DstID: dst, Rel: rel, Policy: "follow_approved", Origin: origin, Meta: json.RawMessage(`{}`), CreatedBy: "u1"}
}
func addLink(t *testing.T, s *Store, l NewLink) DesignLink {
	t.Helper()
	v, e := s.InsertLink(context.Background(), l)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func TestSourceRenderAdjacencyNeverReturnsIncompleteCycleCheck(t *testing.T) {
	_, s := privateStore(t)
	ctx := context.Background()
	for _, id := range []string{"A", "B", "C", "D"} {
		insert(t, s, sourceArtifact(id, "w"))
	}
	for _, edge := range [][2]string{{"A", "B"}, {"B", "C"}, {"C", "D"}, {"D", "A"}} {
		addLink(t, s, sourceLink(edge[0], edge[1], "embeds", "explicit"))
	}
	_, e := s.RenderAdjacency(ctx, []string{"A"}, 3)
	eq(t, e != nil, true)
	complete, e := s.RenderAdjacency(ctx, []string{"A"}, 4)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, Reaches(complete, "B", "A", 4), true)
}
func TestSourceLinksExtractedReplaceAndHardDeleteBreaksBacklinks(t *testing.T) {
	_, s := privateStore(t)
	ctx := context.Background()
	for _, id := range []string{"A", "B", "C"} {
		insert(t, s, sourceArtifact(id, "w1"))
	}
	changed, e := s.ReplaceExtracted(ctx, "A", []NewLink{sourceLink("A", "B", "embeds", "extracted")})
	if e != nil {
		t.Fatal(e)
	}
	eq(t, changed, true)
	addLink(t, s, sourceLink("B", "C", "embeds", "explicit"))
	_, e = s.InsertLink(ctx, sourceLink("B", "C", "embeds", "explicit"))
	errKind(t, e, core.Conflict)
	out, e := s.LinksOut(ctx, "A")
	if e != nil {
		t.Fatal(e)
	}
	eq(t, len(out), 1)
	in, e := s.LinksIn(ctx, "C")
	if e != nil {
		t.Fatal(e)
	}
	eq(t, len(in), 1)
	nOut, nIn, e := s.LinkCounts(ctx, "B")
	if e != nil {
		t.Fatal(e)
	}
	eq(t, []int64{nOut, nIn}, []int64{1, 1})
	adj, e := s.RenderAdjacency(ctx, []string{"A"}, 100)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, Reaches(adj, "A", "C", 100), true)
	if _, e = s.ReplaceExtracted(ctx, "A", []NewLink{sourceLink("A", "C", "references", "extracted")}); e != nil {
		t.Fatal(e)
	}
	out, e = s.LinksOut(ctx, "A")
	if e != nil {
		t.Fatal(e)
	}
	eq(t, len(out), 1)
	eq(t, out[0].DstID, "C")
	if _, e = s.DeleteArtifact(ctx, "C"); e != nil {
		t.Fatal(e)
	}
	back, e := s.LinksOut(ctx, "B")
	if e != nil {
		t.Fatal(e)
	}
	eq(t, back[0].Broken, true)
}
func TestSourceGraphReachesAndDepth(t *testing.T) {
	g := Adjacency{"b": {"c"}, "c": {"a"}, "x": {"y"}}
	eq(t, Reaches(g, "b", "a", 1000), true)
	eq(t, Reaches(g, "x", "a", 1000), false)
	eq(t, Reaches(g, "a", "a", 1000), true)
	g = Adjacency{"a": {"b", "c"}, "b": {"c"}, "c": {"d"}}
	eq(t, DepthBelow(g, "a", 4), uint64(3))
	eq(t, DepthBelow(g, "d", 4), uint64(0))
	long := Adjacency{"n0": {"n1"}, "n1": {"n2"}, "n2": {"n3"}, "n3": {"n4"}, "n4": {"n5"}, "n5": {"n6"}}
	eq(t, DepthBelow(long, "n0", 4), uint64(5))
	eq(t, DepthBelow(Adjacency{"a": {"b"}, "b": {"a"}}, "a", 4) <= 5, true)
}
func TestSourceProtectedVersionsHeadApprovalPublishSignalAndBlobUsage(t *testing.T) {
	_, s := privateStore(t)
	ctx := context.Background()
	insert(t, s, sourceArtifact("A", "w1"))
	vs := []DesignVersion{}
	for _, sha := range []string{"s1", "s2", "s3", "s4"} {
		vs = append(vs, commit(t, s, sourceVersion("A", sha), nil))
	}
	if e := s.SetApproved(ctx, "A", vs[0].ID, "approved"); e != nil {
		t.Fatal(e)
	}
	if _, e := s.InsertPublish(ctx, NewPublish{ArtifactID: "A", VersionID: vs[1].ID, Target: "zip", PinnedSet: json.RawMessage(`[]`), CreatedBy: "u1"}); e != nil {
		t.Fatal(e)
	}
	if _, e := s.InsertSignal(ctx, NewSignal{WorkspaceID: "w1", ArtifactID: "A", VersionID: &vs[2].ID, Kind: "variant_chosen", ActorKind: "user", ActorID: "u1", Payload: json.RawMessage(`{}`)}); e != nil {
		t.Fatal(e)
	}
	p, e := s.ProtectedVersions(ctx, required(t, s, "A"))
	if e != nil {
		t.Fatal(e)
	}
	for _, v := range vs {
		eq(t, p[v.ID], true)
	}
	used, e := s.BlobInUse(ctx, "s1")
	if e != nil {
		t.Fatal(e)
	}
	eq(t, used, true)
	used, e = s.BlobInUse(ctx, "zz")
	if e != nil {
		t.Fatal(e)
	}
	eq(t, used, false)
}
func TestSourcePruneRechecksEveryProtectionAddedAfterPlan(t *testing.T) {
	_, s := privateStore(t)
	ctx := context.Background()
	insert(t, s, sourceArtifact("A", "w"))
	insert(t, s, sourceArtifact("B", "w"))
	vs := []DesignVersion{}
	ids := []string{}
	for i := 0; i < 7; i++ {
		v := commit(t, s, sourceVersion("A", string(rune('a'+i))), nil)
		vs = append(vs, v)
		ids = append(ids, v.ID)
	}
	if e := s.SetApproved(ctx, "A", vs[0].ID, "approved"); e != nil {
		t.Fatal(e)
	}
	l := sourceLink("B", "A", "references", "explicit")
	l.Policy = "pinned"
	l.PinnedVersionID = &vs[1].ID
	addLink(t, s, l)
	pins, _ := json.Marshal([]map[string]string{{"artifact_id": "A", "version_id": vs[3].ID}})
	if _, e := s.InsertPublish(ctx, NewPublish{ArtifactID: "A", VersionID: vs[2].ID, Target: "local", CreatedBy: "u1", PinnedSet: pins}); e != nil {
		t.Fatal(e)
	}
	if _, e := s.InsertSignal(ctx, NewSignal{WorkspaceID: "w", ArtifactID: "A", VersionID: &vs[4].ID, Kind: "status_change", ActorKind: "user", ActorID: "u1", Payload: json.RawMessage(`{}`)}); e != nil {
		t.Fatal(e)
	}
	deleted, e := s.DeleteVersions(ctx, ids)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, deleted.IDs, []string{vs[5].ID})
	for _, i := range []int{0, 1, 2, 3, 4, 6} {
		v, e := s.GetVersion(ctx, vs[i].ID)
		if e != nil {
			t.Fatal(e)
		}
		eq(t, v != nil, true)
	}
	eq(t, s.SetApproved(ctx, "A", vs[5].ID, "approved") != nil, true)
	l.PinnedVersionID = &vs[5].ID
	l.SrcNode = "new"
	_, e = s.InsertLink(ctx, l)
	eq(t, e != nil, true)
	pins, _ = json.Marshal([]map[string]string{{"artifact_id": "A", "version_id": vs[5].ID}})
	_, e = s.InsertPublish(ctx, NewPublish{ArtifactID: "A", VersionID: vs[6].ID, Target: "local", CreatedBy: "u1", PinnedSet: pins})
	eq(t, e != nil, true)
}
func TestSourceRacingApprovalAndPruneNeverAcknowledgeDanglingVersion(t *testing.T) {
	_, s := privateStore(t)
	ctx := context.Background()
	insert(t, s, sourceArtifact("A", "w"))
	for i := 0; i < 10; i++ {
		old := commit(t, s, sourceVersion("A", "old"), nil)
		commit(t, s, sourceVersion("A", "head"), nil)
		var approval error
		var removed PrunedVersions
		var pruneErr error
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); approval = s.SetApproved(ctx, "A", old.ID, "approved") }()
		go func() { defer wg.Done(); removed, pruneErr = s.DeleteVersions(ctx, []string{old.ID}) }()
		wg.Wait()
		if pruneErr != nil {
			t.Fatal(pruneErr)
		}
		if approval == nil {
			eq(t, len(removed.IDs), 0)
			v, e := s.GetVersion(ctx, old.ID)
			if e != nil {
				t.Fatal(e)
			}
			eq(t, v != nil, true)
		} else {
			eq(t, removed.IDs, []string{old.ID})
		}
	}
}
func TestGraphReferenceVersionChecksRollbackReplacementAndPosterUsage(t *testing.T) {
	_, s := privateStore(t)
	ctx := context.Background()
	for _, id := range []string{"A", "B", "C"} {
		insert(t, s, sourceArtifact(id, "w"))
	}
	a := commit(t, s, sourceVersion("A", "a"), nil)
	b := commit(t, s, sourceVersion("B", "b"), nil)
	l := sourceLink("A", "B", "embeds", "extracted")
	l.SrcVersionID = &a.ID
	l.PinnedVersionID = &b.ID
	if _, e := s.ReplaceExtracted(ctx, "A", []NewLink{l}); e != nil {
		t.Fatal(e)
	}
	l.SrcVersionID = &b.ID
	_, e := s.ReplaceExtracted(ctx, "A", []NewLink{l})
	errKind(t, e, core.Conflict)
	out, e := s.LinksOut(ctx, "A")
	if e != nil {
		t.Fatal(e)
	}
	eq(t, len(out), 1)
	eq(t, out[0].SrcVersionID, &a.ID)
	pins, _ := json.Marshal([]map[string]string{{"artifact_id": "B", "version_id": b.ID, "poster_blob": "poster"}})
	if _, e = s.InsertPublish(ctx, NewPublish{ArtifactID: "A", VersionID: a.ID, Target: "zip", PinnedSet: pins, CreatedBy: "u1"}); e != nil {
		t.Fatal(e)
	}
	used, e := s.BlobInUse(ctx, "poster")
	if e != nil {
		t.Fatal(e)
	}
	eq(t, used, true)
	blobs, e := s.ReferencedBlobs(ctx)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, blobs["poster"], true)
	refs, e := s.ReferenceCounts(ctx, []string{"B", "C"})
	if e != nil {
		t.Fatal(e)
	}
	eq(t, refs["B"], int64(1))
	eq(t, refs["C"], int64(0))
	touch, e := s.LinksTouching(ctx, []string{"A", "B"}, true, true)
	if e != nil {
		t.Fatal(e)
	}
	sort.Slice(touch, func(i, j int) bool { return touch[i].ID < touch[j].ID })
	eq(t, len(touch), 1)
}
