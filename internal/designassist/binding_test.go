package designassist

import (
	"context"
	"otto/internal/designhall"
	"testing"
)

func TestRuntimeUsesExactDesignAuthority(t *testing.T) {
	o := privateRuntimeOptions(t)
	r, e := New(context.Background(), o)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close(context.Background())
	if !r.UsesDesign(o.Design) || r.UsesDesign(designhall.NewService(o.Design.Store(), o.Design.DataDir(), o.Events)) || r.UsesDesign(nil) || (*Runtime)(nil).UsesDesign(o.Design) || (&Runtime{}).UsesDesign(o.Design) {
		t.Fatal("design authority identity changed")
	}
}
