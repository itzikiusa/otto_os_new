package skillrepo

import (
	"errors"
	"otto/internal/core"
	"testing"
)

func TestEvalTimestampSourceDiagnostic(t *testing.T) {
	_, e := evalTimestamp("yesterday")
	var d core.Error
	if !errors.As(e, &d) || d.Kind != core.Internal || d.Detail != "bad timestamp 'yesterday': premature end of input" {
		t.Fatalf("source timestamp error: %#v", e)
	}
	e = evalRepoError("skill eval", e)
	if !errors.As(e, &d) || d.Detail != "bad timestamp 'yesterday': premature end of input" {
		t.Fatalf("source error wrapped: %#v", e)
	}
}
