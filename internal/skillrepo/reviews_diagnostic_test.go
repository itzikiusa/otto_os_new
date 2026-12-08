package skillrepo

import (
	"errors"
	"otto/internal/core"
	"testing"
)

func TestSourceReviewTimestampFailureKeepsConvertDiagnostic(t *testing.T) {
	ctx, r, s := reviewRepo(t)
	v := makeReview(t, ctx, r)
	if _, e := s.Writer.Exec(`UPDATE skill_reviews SET created_at='yesterday' WHERE id=?`, v.ID); e != nil {
		t.Fatal(e)
	}
	_, e := r.Get(ctx, v.ID)
	var domain core.Error
	if !errors.As(e, &domain) || domain.Kind != core.Internal || domain.Detail != "bad timestamp 'yesterday': premature end of input" {
		t.Fatalf("%#v", e)
	}
}
