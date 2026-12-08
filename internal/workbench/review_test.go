package workbench

import (
	"context"
	"errors"
	"otto/internal/core"
	"strings"
	"testing"
)

func TestSourceTimestampConversionDoesNotAcquireQueryErrorPrefix(t *testing.T) {
	r, s := fixture(t)
	d := create(t, r, at(1000))
	if _, e := s.Writer.Exec(`UPDATE workbench_docs SET created_at='invalid timestamp' WHERE id=?`, d.ID); e != nil {
		t.Fatal(e)
	}
	for _, fetch := range []func() error{func() error { _, e := r.GetMeta(context.Background(), "ws1", "u1", d.ID); return e }, func() error { _, e := r.List(context.Background(), "ws1", "u1", false); return e }} {
		e := fetch()
		var converted core.Error
		if !errors.As(e, &converted) || converted.Kind != core.Internal || !strings.HasPrefix(converted.Detail, "bad timestamp 'invalid timestamp': ") {
			t.Fatal(e)
		}
	}
}
