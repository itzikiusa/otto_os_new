package runtime

import (
	"context"
	"encoding/json"
	"testing"

	"otto/internal/orderedjson"
	"otto/internal/swarm"
	"otto/internal/swarmrepo"
)

func TestRecruitedSchedulePersistsOnceParsedNumberAndSourceObjectOrder(t *testing.T) {
	w := routingWorld(t)
	ctx := context.Background()
	run := w.run(t, "recruit")
	recruited := swarm.ParseRecruited(`{"name":"A","title":"Engineer","specialization":"","soul_md":"","scope_md":"","skills":[],"suggested_provider":"claude","suggested_schedule":{"z":8.016964310355091e-172,"a":1.0}}`)
	if recruited == nil || recruited.SuggestedSchedule == nil {
		t.Fatal(recruited)
	}
	if string(*recruited.SuggestedSchedule) != `{"z":8.016964310355092e-172,"a":1.0}` {
		t.Fatal("unexpected source-oracle first parse", string(*recruited.SuggestedSchedule))
	}
	raw, e := json.Marshal(recruited)
	if e != nil {
		t.Fatal(e)
	}
	_, e = w.h.options.Repository.UpdateRunMaterializedResult(ctx, run.ID, swarmrepo.RunPatch{Result: nullablePointer(valuePointer(json.RawMessage(raw)))})
	if e != nil {
		t.Fatal(e)
	}
	var saved string
	if e = w.h.options.Store.Reader.QueryRowContext(ctx, `SELECT result_json FROM swarm_runs WHERE id=?`, run.ID).Scan(&saved); e != nil {
		t.Fatal(e)
	}
	var fields map[string]json.RawMessage
	if e = json.Unmarshal([]byte(saved), &fields); e != nil {
		t.Fatal(e)
	}
	if string(fields["suggested_schedule"]) != string(*recruited.SuggestedSchedule) {
		t.Fatalf("once-parsed schedule reparsed at SQL write: saved=%s original=%s", fields["suggested_schedule"], *recruited.SuggestedSchedule)
	}
	// Source GetRun then performs one fresh read parse; that is intentionally
	// distinct from preserving the already-materialized value at its write.
	value, e := orderedjson.Decode(*recruited.SuggestedSchedule)
	if e != nil {
		t.Fatal(e)
	}
	expected, e := orderedjson.Marshal(value)
	if e != nil {
		t.Fatal(e)
	}
	selected, e := w.h.options.Repository.GetRun(ctx, run.ID)
	if e != nil || selected.Result == nil {
		t.Fatal(selected, e)
	}
	if e = json.Unmarshal(*selected.Result, &fields); e != nil {
		t.Fatal(e)
	}
	if string(fields["suggested_schedule"]) != string(expected) {
		t.Fatal("source read must parse exactly once", string(fields["suggested_schedule"]), string(expected))
	}
}

func TestTrustedRunResultKeepsFreshMutationAndNullBoundaries(t *testing.T) {
	w := routingWorld(t)
	ctx := context.Background()
	run := w.run(t, "recruit")
	repo := w.h.options.Repository
	fresh := json.RawMessage(`{"z":8.016964310355091e-172,"a":1.0}`)
	if _, e := repo.UpdateRun(ctx, run.ID, swarmrepo.RunPatch{Result: nullablePointer(&fresh)}); e != nil {
		t.Fatal(e)
	}
	saved := func() string {
		t.Helper()
		var raw string
		if e := w.h.options.Store.Reader.QueryRowContext(ctx, `SELECT result_json FROM swarm_runs WHERE id=?`, run.ID).Scan(&raw); e != nil {
			t.Fatal(e)
		}
		return raw
	}
	if got := saved(); got != `{"z":8.016964310355092e-172,"a":1.0}` {
		t.Fatal("fresh input parser changed", got)
	}
	invalid := json.RawMessage(`{"broken":`)
	if _, e := repo.UpdateRunMaterializedResult(ctx, run.ID, swarmrepo.RunPatch{Result: nullablePointer(&invalid), Summary: nullablePointer(valuePointer("must-not-write"))}); e == nil {
		t.Fatal("malformed trusted result accepted")
	}
	current, e := repo.GetRun(ctx, run.ID)
	if e != nil || current.Summary != nil {
		t.Fatal(current, e)
	}
	null := json.RawMessage(`null`)
	if _, e = repo.UpdateRunMaterializedResult(ctx, run.ID, swarmrepo.RunPatch{Result: nullablePointer(&null), Status: valuePointer("done")}); e != nil || saved() != "null" {
		t.Fatal(e)
	}
	current, e = repo.GetRun(ctx, run.ID)
	if e != nil || current.Result == nil || string(*current.Result) != "null" || current.Status != "done" {
		t.Fatal(current, e)
	}
	var sqlNull *json.RawMessage
	if _, e = repo.UpdateRunMaterializedResult(ctx, run.ID, swarmrepo.RunPatch{Result: &sqlNull}); e != nil {
		t.Fatal(e)
	}
	current, e = repo.GetRun(ctx, run.ID)
	if e != nil || current.Result != nil || current.Status != "done" {
		t.Fatal(current, e)
	}
}
