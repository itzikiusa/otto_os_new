package app

import (
	"context"
	"errors"
	"testing"
)

type selectedUnknownWrappedError struct{}

func (selectedUnknownWrappedError) Error() string { return "synthetic original Wait failure" }
func (selectedUnknownWrappedError) Unwrap() error { return nil }
func TestSelectedCancellationPreservesUnknownWrappedLeaf(t *testing.T) {
	unknown := selectedUnknownWrappedError{}
	if onlySelectedCancellation(unknown) || onlySelectedCancellation(errors.Join(context.Canceled, unknown)) {
		t.Fatal("unknown Wait failure with nil unwrap erased as normal cancellation")
	}
	if !onlySelectedCancellation(errors.Join(context.Canceled, context.Canceled)) {
		t.Fatal("actual cancellation-only shutdown rejected")
	}
}
