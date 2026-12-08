package designhall

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
)

func TestReviewVariantAcceptanceRetainsSourceSignalObjectOrder(t *testing.T) {
	s, _ := privateService(t)
	ctx := context.Background()
	a := createContent(t, s, "html", "Hero", []byte("<h1>base</h1>")).Artifact
	one, e := s.CommitVariant(ctx, a, []byte("<h1>one</h1>"), "ordered-run", 1, a.HeadVersionID, UserAuthor("u1"), "one", json.RawMessage(`{"assist":{"direction":"explore"}}`))
	if e != nil {
		t.Fatal(e)
	}
	two, e := s.CommitVariant(ctx, a, []byte("<h1>two</h1>"), "ordered-run", 2, a.HeadVersionID, UserAuthor("u1"), "two", json.RawMessage(`{"assist":{"direction":"calm"}}`))
	if e != nil {
		t.Fatal(e)
	}
	out, e := s.AcceptVariant(ctx, a.ID, one.ID, UserAuthor("u1"), false)
	if e != nil {
		t.Fatal(e)
	}
	accepted, e := s.Store().ListSignals(ctx, nil, &a.ID, str("variant_accepted"), nil, 10)
	if e != nil || len(accepted) != 1 {
		t.Fatal(accepted, e)
	}
	want := fmt.Sprintf(`{"run_id":"ordered-run","k":1,"direction":"explore","format":"html","main_version_id":%q,"rejected_version_ids":[%q]}`, out.Saved.Version.ID, two.ID)
	if string(accepted[0].Payload) != want {
		t.Errorf("source accepted signal object order differs\ngot %s\nwant%s", accepted[0].Payload, want)
	}
	rejected, e := s.Store().ListSignals(ctx, nil, &a.ID, str("variant_rejected"), nil, 10)
	if e != nil || len(rejected) != 1 {
		t.Fatal(rejected, e)
	}
	want = fmt.Sprintf(`{"run_id":"ordered-run","k":2,"direction":"calm","format":"html","chosen_version_id":%q}`, one.ID)
	if string(rejected[0].Payload) != want {
		t.Errorf("source rejected signal object order differs\ngot %s\nwant%s", rejected[0].Payload, want)
	}
}
