package designhall

import (
	"context"
	"testing"
)

func TestSourceReferenceCountsBatchMatchesSingle(t *testing.T) {
	_, s := privateStore(t)
	ctx := context.Background()
	for _, id := range []string{"A", "B", "C", "D"} {
		insert(t, s, sourceArtifact(id, "w1"))
	}
	for _, edge := range [][3]string{{"B", "A", "embeds"}, {"C", "A", "references"}, {"C", "A", "derives_from"}, {"A", "A", "references"}, {"A", "B", "references"}} {
		addLink(t, s, sourceLink(edge[0], edge[1], edge[2], "user"))
	}
	m, e := s.ReferenceCounts(ctx, []string{"A", "B", "C", "D"})
	if e != nil {
		t.Fatal(e)
	}
	for _, id := range []string{"A", "B", "C", "D"} {
		single, e := s.ReferenceCount(ctx, id)
		if e != nil {
			t.Fatal(e)
		}
		eq(t, m[id], single)
	}
	eq(t, m["A"], int64(2))
	empty, e := s.ReferenceCounts(ctx, []string{})
	if e != nil {
		t.Fatal(e)
	}
	eq(t, len(empty), 0)
}
