package improve

import (
	"context"
	"errors"
	"otto/internal/chronotime"
	"reflect"
	"strings"
	"testing"
)

func TestSourceRecoveryRunCompletionUsesLatestCadencePreservesSettings(t *testing.T) {
	t.Parallel()
	for _, pair := range [][2]uint32{{1440, 60}, {60, 1440}} {
		e, f := manualEngine(t)
		now := chronotime.Now()
		old := DefaultConfig()
		old.CadenceMinutes = pair[0]
		old.LastRunAt = &now
		next, x := NextRun(old, now)
		if x != nil {
			t.Fatal(x)
		}
		old.NextRunAt = &next
		_, x = f.s.Writer.Exec(`UPDATE workspaces SET settings_json=? WHERE id=?`, digestRecord(map[string]any{"keep": "user edit", "self_improvement": map[string]any{"cadence_minutes": pair[1], "enabled": true}}), f.ws)
		if x != nil {
			t.Fatal(x)
		}
		if x = e.persistRunSchedule(context.Background(), f.ws, old); x != nil {
			t.Fatal(x)
		}
		ws, x := e.workspaces.Get(context.Background(), f.ws)
		if x != nil {
			t.Fatal(x)
		}
		cfg := cfgForWorkspace(ws)
		want, x := NextRun(cfg, now)
		if x != nil || cfg.NextRunAt == nil || !cfg.NextRunAt.Equal(want) || !cfg.Enabled {
			t.Fatal(cfg, x)
		}
		keep := ws.Settings.(map[string]any)["keep"]
		if keep != "user edit" {
			t.Fatal(ws.Settings)
		}
	}
}
func TestSourceSelfImproveProviderOverrideDrivesRun(t *testing.T) {
	t.Parallel()
	var seen []string
	e, f := evolveEngine(t, proposalFunc(func(_ context.Context, _, _, provider string) (Proposal, error) {
		seen = append(seen, provider)
		return Proposal{RunSummary: "s"}, nil
	}))
	_, x := f.s.Writer.Exec(`UPDATE workspaces SET settings_json='{"self_improvement":{"providers":["codex"]}}' WHERE id=?`, f.ws)
	if x != nil {
		t.Fatal(x)
	}
	s := evidenceSession(t, e, f, "agy")
	trailEvidence(t, f, s, "user", "prompt", "intentional correction")
	for i, providers := range [][]string{{"grok", "agy"}, {}} {
		seen = nil
		r, x := e.repo.createRunForTrigger(context.Background(), f.ws, TriggerManual)
		if x != nil {
			t.Fatal(x)
		}
		if x = e.ExecuteRunWithAutonomyProviders(context.Background(), r.ID, f.ws, TriggerManual, Propose, providers); x != nil {
			t.Fatal(x)
		}
		want := []string{"grok", "agy"}
		if i == 1 {
			want = []string{"codex"}
		}
		if !reflect.DeepEqual(seen, want) {
			t.Fatal(seen, want)
		}
	}
}
func TestWorkspaceRunManualDisabledSkipsEmptyAndAdvancesSchedule(t *testing.T) {
	t.Parallel()
	e, f := manualEngine(t)
	id, x := e.RunForWorkspace(context.Background(), f.ws, TriggerManual)
	if x != nil {
		t.Fatal(x)
	}
	r, x := e.GetRun(context.Background(), id)
	if x != nil || r.Status != RunSkipped || r.Summary != "no sessions in window" || r.SessionsReviewed != 0 {
		t.Fatal(r, x)
	}
	ws, x := e.workspaces.Get(context.Background(), f.ws)
	if x != nil {
		t.Fatal(x)
	}
	cfg := cfgForWorkspace(ws)
	if cfg.LastRunAt == nil || cfg.NextRunAt == nil || cfg.Enabled {
		t.Fatal(cfg)
	}
}
func TestWorkspaceRunMergesPartialProviderFailureAndLabelsEdits(t *testing.T) {
	t.Parallel()
	e, f := evolveEngine(t, proposalFunc(func(_ context.Context, _, _, provider string) (Proposal, error) {
		if provider == "bad" {
			return Proposal{}, errors.New("owned unavailable")
		}
		return Proposal{RunSummary: "  learned  ", Edits: []ProposedEdit{{ID: "e", TargetType: Memory, TargetRef: "MEMORY.md", Kind: Add, Risk: Low, DedupChecked: true, Patch: EditPatch{After: "source recommendation"}}}}, nil
	}))
	_, x := f.s.Writer.Exec(`UPDATE workspaces SET settings_json='{"self_improvement":{"providers":["bad","codex"],"autonomy":"propose"}}' WHERE id=?`, f.ws)
	if x != nil {
		t.Fatal(x)
	}
	s := evidenceSession(t, e, f, "agy")
	trailEvidence(t, f, s, "user", "note", "owned correction")
	id, x := e.RunForWorkspace(context.Background(), f.ws, TriggerManual)
	if x != nil {
		t.Fatal(x)
	}
	r, x := e.GetRun(context.Background(), id)
	if x != nil || r.Status != RunDone || r.SessionsReviewed != 1 || r.Pending != 1 || r.Summary != "[codex] learned\n\n(skipped: bad: owned unavailable)" {
		t.Fatal(r, x)
	}
	edits, x := e.ListEditsByRun(context.Background(), id)
	if x != nil || len(edits) != 1 || edits[0].Rationale != "[via codex]" {
		t.Fatal(edits, x)
	}
}
func TestWorkspaceAllProvidersFailStillAdvancesSchedule(t *testing.T) {
	t.Parallel()
	e, f := evolveEngine(t, proposalFunc(func(context.Context, string, string, string) (Proposal, error) {
		return Proposal{}, errors.New("owned failure")
	}))
	s := evidenceSession(t, e, f, "agy")
	trailEvidence(t, f, s, "user", "note", "owned correction")
	id, x := e.RunForWorkspace(context.Background(), f.ws, TriggerScheduled)
	if x != nil {
		t.Fatal(x)
	}
	r, x := e.GetRun(context.Background(), id)
	if x != nil || r.Status != RunFailed || r.Error == nil || !strings.Contains(*r.Error, "owned failure") {
		t.Fatal(r, x)
	}
	ws, x := e.workspaces.Get(context.Background(), f.ws)
	if x != nil || cfgForWorkspace(ws).LastRunAt == nil {
		t.Fatal(ws, x)
	}
}
