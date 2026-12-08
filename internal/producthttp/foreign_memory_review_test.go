package producthttp

import (
	"otto/internal/memory"
	"otto/internal/product"
	"testing"
)

func TestReviewMemoryIngestRejectsForeignStoreFacade(t *testing.T) {
	t.Parallel()
	local, foreign := privateFixture(t), privateFixture(t)
	mem, e := memory.New(foreign.store)
	if e != nil {
		t.Fatal(e)
	}
	defer mem.Close()
	fac, e := product.NewProductMemory(mem)
	if e != nil {
		t.Fatal(e)
	}
	o := local.h.o
	o.Memory = fac
	if _, e := New(o); e == nil {
		t.Fatal("Product HTTP accepted memory facade bound to a different Store than its authorized repository")
	}
}
