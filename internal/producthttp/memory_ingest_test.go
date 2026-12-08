package producthttp

import (
	"context"
	"otto/internal/memory"
	"otto/internal/product"
	"otto/internal/productrepo"
	"testing"
)

func TestSourceMemoryIngestSharedFacadeNoBodyAndCandidateCount(t *testing.T) {
	t.Parallel()
	f := privateFixture(t)
	ctx := context.Background()
	mem, e := memory.New(f.store)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(mem.Close)
	fac, e := product.NewProductMemory(mem)
	if e != nil {
		t.Fatal(e)
	}
	o := f.h.o
	o.Memory = fac
	f.h, e = New(o)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.repo.CreateLearning(ctx, productrepo.NewLearning{WorkspaceID: "other", Kind: "rule", Title: "foreign", Body: "source shared memory", RefsJSON: "[]", CreatedBy: "bob"}); e != nil {
		t.Fatal(e)
	}
	path := "/api/v1/workspaces/ws/product/stories/missing/memory/ingest"
	for _, c := range []struct {
		who, method string
		want        int
	}{{"", "POST", 401}, {"", "PURGE", 401}, {"view", "POST", 403}, {"bob", "POST", 403}, {"alice", "PURGE", 405}, {"alice", "POST", 200}, {"alice", "POST", 200}} {
		w := f.body(t, c.who, c.method, path, "invalid and ignored", "text/plain")
		if w.Code != c.want {
			t.Fatalf("%+v: %d %s", c, w.Code, w.Body.String())
		}
		if c.want == 200 && w.Body.String() != `{"ingested":1}` {
			t.Fatal(w.Body.String())
		}
	}
	rows, e := mem.List(ctx, "ws", memory.ListFilter{Limit: 100})
	if e != nil || len(rows) != 1 || rows[0].Title != "foreign" {
		t.Fatal(rows, e)
	}
}
