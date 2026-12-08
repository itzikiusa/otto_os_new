//go:build otto_review_engine_tests && !otto_git_plugin_only

package review

import (
	"context"
	"otto/internal/gitservice"
	"otto/internal/identity"
	"otto/internal/orderedjson"
	"testing"
)

func TestSourcePRDraftRunAssociationIsInternalAndBeforeTurn(t *testing.T) {
	r, _, _ := newReviewRuntimeFixture(t)
	// This is the real managed producer entrypoint signature; no CLI is executed
	// by this metadata-only regression. The source root fixture owns full turns.
	var _ func(context.Context, identity.User, gitservice.Repo, DraftPRRequest, string) (DraftPRResponse, error) = r.DraftPRForRun
	id := "owned-run"
	raw, x := r.draftMetaForRun(context.Background(), "pr-draft", &id)
	must(t, x)
	value, x := orderedjson.Decode(raw)
	must(t, x)
	obj := value.(*orderedjson.Object)
	if v, _ := obj.Get("source"); v != "pr-draft" {
		t.Fatal(v)
	}
	if v, _ := obj.Get("run_id"); v != id {
		t.Fatal(v)
	}
	if v, _ := obj.Get("lean_turn"); v != true {
		t.Fatal(v)
	}
	raw, x = r.draftMetaForRun(context.Background(), "pr-draft", nil)
	must(t, x)
	value, x = orderedjson.Decode(raw)
	must(t, x)
	if _, present := value.(*orderedjson.Object).Get("run_id"); present {
		t.Fatal("ordinary HTTP draft acquired internal run authority")
	}
}
