package budget

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"os"
	"otto/internal/settings"
	"otto/internal/state"
	"otto/internal/state/testfixture"
	"otto/internal/usage/reportmodel"
	"strings"
	"testing"
)

var fixtures *testfixture.Pool

func TestMain(m *testing.M) {
	root, e := os.MkdirTemp("", "otto-budget-tests-")
	if e != nil {
		panic(e)
	}
	fixtures, e = testfixture.New(context.Background(), root)
	if e != nil {
		panic(e)
	}
	code := m.Run()
	_ = fixtures.Close()
	_ = os.RemoveAll(root)
	os.Exit(code)
}

type recordingTotals struct {
	foreground, strict, background int
	days                           uint32
	otto                           bool
	rows                           []reportmodel.SessionTotals
	err                            error
	available                      bool
}

func (r *recordingTotals) SessionTotals(_ context.Context, d uint32, o bool) ([]reportmodel.SessionTotals, error) {
	r.foreground++
	r.days = d
	r.otto = o
	return r.rows, r.err
}
func (r *recordingTotals) SessionTotalsForBudget(_ context.Context, d uint32, o bool) ([]reportmodel.SessionTotals, error) {
	r.strict++
	r.days = d
	r.otto = o
	return r.rows, r.err
}
func (r *recordingTotals) SessionTotalsBackground(_ context.Context, d uint32, o bool) ([]reportmodel.SessionTotals, bool) {
	r.background++
	r.days = d
	r.otto = o
	return r.rows, r.available
}
func fixture(t *testing.T, r TotalsReader) (*Service, *state.Store) {
	t.Helper()
	s, _, e := fixtures.Clone(context.Background(), t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = s.Close() })
	svc, e := New(s, r)
	if e != nil {
		t.Fatal(e)
	}
	return svc, s
}
func save(t *testing.T, s *Service, c Config) {
	t.Helper()
	if e := s.SaveConfig(context.Background(), c); e != nil {
		t.Fatal(e)
	}
}
func TestSourceUnavailableSpendRespectsOnlyExplicitRelevantBlockingCaps(t *testing.T) {
	r := &recordingTotals{err: errors.New("unavailable")}
	s, _ := fixture(t, r)
	ctx := context.Background()
	c := wsCap("budget-ws", 10, true)
	save(t, s, c)
	v := s.CheckBudget(ctx, "budget-ws", "codex")
	if !v.Blocked {
		t.Fatal(v)
	}
	if v.Exceeded {
		t.Fatal(v)
	}
	if v.Reason == nil || !strings.Contains(*v.Reason, "unavailable") {
		t.Fatal(v)
	}
	if s.CheckBudget(ctx, "other-ws", "codex").Blocked {
		t.Fatal("other ws")
	}
	c.BlockOnExceed = false
	save(t, s, c)
	if s.CheckBudget(ctx, "budget-ws", "codex").Blocked {
		t.Fatal("warn only")
	}
	c.BlockOnExceed = true
	c.Enforce = false
	save(t, s, c)
	if s.CheckBudget(ctx, "budget-ws", "codex").Blocked {
		t.Fatal("off")
	}
	c.Enforce = true
	c.Workspaces[0].MonthlyUSD = 0
	save(t, s, c)
	if s.CheckBudget(ctx, "budget-ws", "codex").Blocked {
		t.Fatal("zero")
	}
	c.Providers = append(c.Providers, ProviderBudget{"codex", 10})
	save(t, s, c)
	if !s.CheckBudget(ctx, "other-ws", "codex").Blocked {
		t.Fatal("provider")
	}
	if s.CheckBudget(ctx, "other-ws", "grok").Blocked {
		t.Fatal("other provider")
	}
	if r.strict != 3 || r.foreground != 0 || r.background != 0 || r.days != 30 || !r.otto {
		t.Fatal(r)
	}
}
func TestSourceAnUnparsableConfigIsAnErrorAndAdmissionFailsClosed(t *testing.T) {
	r := &recordingTotals{}
	s, store := fixture(t, r)
	ctx := context.Background()
	if c, e := s.ReadConfig(ctx); e != nil || c != nil {
		t.Fatal(c, e)
	}
	if s.CheckBudget(ctx, "budget-ws", "codex").Blocked {
		t.Fatal("never saved")
	}
	if e := settings.New(store).Put(ctx, "usage_budgets", []byte(`{"enforce":"yes please"}`)); e != nil {
		t.Fatal(e)
	}
	if _, e := s.TryConfig(ctx); e == nil {
		t.Fatal("parse error lost")
	}
	v := s.CheckBudget(ctx, "budget-ws", "codex")
	if !v.Blocked || v.Exceeded {
		t.Fatal(v)
	}
	if v.Reason == nil || !strings.Contains(*v.Reason, "Budget settings unavailable") {
		t.Fatal(v)
	}
	if r.strict+r.foreground+r.background != 0 {
		t.Fatal(r)
	}
}
func TestServiceStatusReadModesLabelsAndFailures(t *testing.T) {
	r := &recordingTotals{rows: []reportmodel.SessionTotals{spend("a", "codex", 10)}}
	s, store := fixture(t, r)
	ctx := context.Background()
	if _, e := store.Writer.Exec(`INSERT INTO workspaces(id,name,root_path,settings_json,archived,created_at)VALUES('a','Actual label','/private/fixture','{}',0,'2026-10-23T00:00:00Z')`); e != nil {
		t.Fatal(e)
	}
	c := wsCap("a", 10, false)
	c.Enforce = false
	c.Workspaces = append(c.Workspaces, WorkspaceBudget{"missing", 3})
	v := s.Status(ctx, c)
	if v.WindowDays != 30 || v.Config.WindowDays != 30 || v.SpendUnavailable || len(v.Rows) != 2 || v.Rows[0].Label == nil || *v.Rows[0].Label != "Actual label" || v.Rows[1].Label != nil || !v.Rows[0].Exceeded {
		t.Fatal(v)
	}
	if r.foreground != 1 || r.strict != 0 || !r.otto {
		t.Fatal(r)
	}
	r.err = errors.New("private failure")
	v = s.Status(ctx, c)
	if !v.SpendUnavailable || len(v.Rows) != 2 || v.Rows[0].SpentUSD != 0 {
		t.Fatal(v)
	}
	if _, ok := s.StatusBackground(ctx, c); ok {
		t.Fatal("unavailable became zero")
	}
	r.available = true
	r.rows = nil
	v, ok := s.StatusBackground(ctx, c)
	if !ok || v.SpendUnavailable || len(v.Rows) != 2 || v.WindowDays != 30 {
		t.Fatal(v, ok)
	}
	if r.foreground != 2 || r.background != 2 || r.strict != 0 {
		t.Fatal(r)
	}
	save(t, s, c)
	stored, e := s.TryConfig(ctx)
	if e != nil || stored.WindowDays != 0 {
		t.Fatal(stored, e)
	}
}
func TestServiceStrictSettingsErrorsAndSamplerFallback(t *testing.T) {
	r := &recordingTotals{}
	s, store := fixture(t, r)
	ctx := context.Background()
	var logs bytes.Buffer
	s.logger = slog.New(slog.NewTextHandler(&logs, nil))
	for _, raw := range []string{`null`, `{"workspaces":[{"workspace_id":"a"}]}`, `{"enforce":null}`} {
		if e := settings.New(store).Put(ctx, "usage_budgets", []byte(raw)); e != nil {
			t.Fatal(e)
		}
		if _, e := s.ReadConfig(ctx); e == nil || !strings.Contains(e.Error(), "stored usage budgets don't parse:") {
			t.Fatal(raw, e)
		}
	}
	if s.StoredConfig(ctx) != nil || s.Config(ctx).Enforce {
		t.Fatal("best effort")
	}
	if !strings.Contains(logs.String(), "usage budgets unreadable; sampler skips this tick") {
		t.Fatal(logs.String())
	}
	if e := store.Close(); e != nil {
		t.Fatal(e)
	}
	if _, e := s.TryConfig(ctx); e == nil {
		t.Fatal("read error swallowed")
	}
	if v := s.CheckBudget(ctx, "a", "codex"); !v.Blocked || v.Exceeded {
		t.Fatal(v)
	}
	if r.strict+r.foreground+r.background != 0 {
		t.Fatal(r)
	}
}
func TestConstructorRejectsMissingDependenciesAndNonfiniteStorage(t *testing.T) {
	var r *recordingTotals
	if _, e := New(nil, r); e == nil {
		t.Fatal("nil dependencies")
	}
	s, store := fixture(t, &recordingTotals{})
	if _, e := New(store, r); e == nil {
		t.Fatal("typed nil")
	}
	c := wsCap("a", 1, true)
	raw, e := json.Marshal(c)
	if e != nil || len(raw) == 0 {
		t.Fatal(e)
	}
	save(t, s, c)
}
func TestStoredValueDuplicateCollapseAndNonfiniteCapsRemainSourceFaithful(t *testing.T) {
	r := &recordingTotals{}
	s, store := fixture(t, r)
	ctx := context.Background()
	raw := []byte(`{"enforce":true,"enforce":false,"workspaces":[{"workspace_id":"a","monthly_usd":1,"monthly_usd":2}]}`)
	if e := settings.New(store).Put(ctx, SettingsKey, raw); e != nil {
		t.Fatal(e)
	}
	cfg, e := s.TryConfig(ctx)
	if e != nil || cfg.Enforce || len(cfg.Workspaces) != 1 || cfg.Workspaces[0].MonthlyUSD != 2 {
		t.Fatal(cfg, e)
	}
	cfg = wsCap("a", math.Inf(1), true)
	save(t, s, cfg)
	stored, e := settings.New(store).Get(ctx, SettingsKey)
	if e != nil || !strings.Contains(string(stored), `"monthly_usd":null`) {
		t.Fatal(string(stored), e)
	}
	if _, e = s.TryConfig(ctx); e == nil {
		t.Fatal("source serialized nonfinite cap must fail typed f64 on read")
	}
	cfg = wsCap("a", 1, true)
	save(t, s, cfg)
	r.rows = []reportmodel.SessionTotals{spend("a", "codex", 1)}
	v := s.CheckBudget(ctx, "a", "codex")
	if !v.Blocked || !v.Exceeded || r.strict != 1 || r.foreground != 0 || r.background != 0 {
		t.Fatal(v, r)
	}
}
