package vaultdocs

import "testing"

func TestIndependentDocsSourcePositionalRequestDefaults(t *testing.T) {
	for _, raw := range []string{`["p",null,[{"provider":"claude"}]]`, `{"prompt":"p","agents":[["claude"]]}`, `{"prompt":"p","agents":[{"provider":"claude"}],"review":{"reviewers":[["claude"]]}}`} {
		t.Run(raw, func(t *testing.T) {
			v, e := DecodeRunRequest([]byte(raw))
			if e != nil || len(v.Agents) != 1 || v.Agents[0].Provider != "claude" {
				t.Fatalf("source-derived structs accept positional defaults: %+v %v", v, e)
			}
		})
	}
	for _, raw := range []string{`["a.md","fix"]`, `["a.md","fix",null,null]`} {
		t.Run(raw, func(t *testing.T) {
			v, e := DecodeRefineRequest([]byte(raw))
			if e != nil || v.Path != "a.md" || v.Prompt != "fix" {
				t.Fatalf("source refine positional request: %+v %v", v, e)
			}
		})
	}
}
func TestIndependentDocsSourceUnknownFieldCaseCannotOverride(t *testing.T) {
	v, e := DecodeRunRequest([]byte(`{"prompt":"p","agents":[{"provider":"claude","Provider":"codex"}],"review":{"reviewers":[{"provider":"claude","Provider":"codex"}],"MAX_ITERATIONS":19}}`))
	if e != nil || len(v.Agents) != 1 || v.Agents[0].Provider != "claude" || v.Review.Reviewers[0].Provider != "claude" || v.Review.MaxIterations != 3 {
		t.Fatalf("source ignores case-variant unknown fields: %+v %+v %v", v, v.Review, e)
	}
}
func TestIndependentDocsResolveRetainedTerminalIntendedConsistency(t *testing.T) {
	s, u := runReadFixture(t)
	ctx := s.ctx
	v := recoveryRun()
	v.ID = "independent-resolve-retained"
	v.State = "done_with_findings"
	if e := s.insertRun(ctx, v); e != nil {
		t.Fatal(e)
	}
	got, e := s.ResolveRun(ctx, u, v.ID, "fixed")
	if e != nil || got.State != "done" {
		t.Fatal(got, e)
	}
	got, e = s.GetRun(ctx, u, v.ID)
	if e != nil || got.State != "done" || got.Review.Outcome == nil || *got.Review.Outcome != "resolved_fixed" {
		t.Fatalf("inherited source terminal-fence race leaves poll stale: %+v %v", got, e)
	}
	s.finalizeRun(ctx, v.ID)
	row, e := s.repo.Get(ctx, v.ID)
	if e != nil || row == nil || row.State != "done" {
		t.Fatal("finalize reverted resolved row", row, e)
	}
}
