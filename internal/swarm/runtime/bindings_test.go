package runtime

import (
	"context"
	"testing"
)

func TestHostBindingsObserveOnlyActualBorrowedAuthorities(t *testing.T) {
	o, _ := hostFixture(t)
	h, e := NewHost(context.Background(), o)
	if e != nil {
		t.Fatal(e)
	}
	defer h.Close()
	b := h.Bindings()
	if b.Store != o.Store || b.Repository != o.Repository || b.Service != o.Service || b.Manager != o.Manager || b.Events != o.Events || b.Secrets != o.Secrets || b.Products != o.Products || b.Home != o.Home || b.DataDir != o.DataDir {
		t.Fatal("bindings replaced actual source authorities")
	}
	b.Store = nil
	b.Home = "/private-unselected"
	if current := h.Bindings(); current.Store != o.Store || current.Home != o.Home {
		t.Fatal("borrowed snapshot mutated Host")
	}
	var absent *Host
	if b := absent.Bindings(); b.Store != nil || b.Manager != nil || b.Service != nil || b.Home != "" {
		t.Fatal("nil Host acquired authority")
	}
}
