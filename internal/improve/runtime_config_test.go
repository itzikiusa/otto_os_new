package improve

import (
	"context"
	"otto/internal/chronotime"
	"testing"
)

func TestConfigMutationReanchorsOnlyChangedCadenceOrEnabled(t *testing.T) {
	t.Parallel()
	e, f := manualEngine(t)
	at, x := chronotime.ParseRFC3339("2026-10-24T10:00:00Z")
	if x != nil {
		t.Fatal(x)
	}
	cfg := DefaultConfig()
	cfg.LastRunAt = &at
	cfg.CadenceMinutes = 1440
	next, x := NextRun(cfg, at)
	if x != nil {
		t.Fatal(x)
	}
	cfg.NextRunAt = &next
	raw, x := WriteConfig([]byte(`{"keep":"value"}`), cfg)
	if x != nil {
		t.Fatal(x)
	}
	if _, x = f.s.Writer.Exec(`UPDATE workspaces SET settings_json=? WHERE id=?`, string(raw), f.ws); x != nil {
		t.Fatal(x)
	}
	req := UpdateConfigRequest{Enabled: true, CadenceMinutes: 60, LookbackHours: 24, SkillAllowlist: []string{}, Autonomy: Propose, Providers: []string{}}
	got, x := e.UpdateConfig(context.Background(), f.ws, req)
	if x != nil || len(got.Providers) != 1 || got.Providers[0] != "claude" || got.LastRunAt == nil || !got.LastRunAt.Equal(at) {
		t.Fatal(got, x)
	}
	want, x := NextRun(got, at)
	if x != nil || got.NextRunAt == nil || !got.NextRunAt.Equal(want) {
		t.Fatal(got, x)
	}
	req.LookbackHours = 42
	req.Providers = []string{"codex"}
	again, x := e.UpdateConfig(context.Background(), f.ws, req)
	if x != nil || again.NextRunAt == nil || !again.NextRunAt.Equal(*got.NextRunAt) || again.LookbackHours != 42 {
		t.Fatal(again, x)
	}
	read, x := e.GetConfig(context.Background(), f.ws)
	if x != nil || read.LookbackHours != 42 {
		t.Fatal(read, x)
	}
}
