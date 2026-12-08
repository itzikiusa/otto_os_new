package daemon

import (
	"context"
	"os"
	"otto/internal/state"
	"otto/internal/usage"
	"otto/internal/usage/tailer"
	"testing"
	"time"
)

func TestUsagePrivateAdaptersExplicitAndFreshPerRestart(t *testing.T) {
	o := privateFixtureBootOptions(t)
	if o.Usage == nil || o.Usage.Engine.Locate == nil || o.Usage.Engine.Installer == nil || o.Usage.Engine.Installer.Runner == nil || o.Usage.Engine.Installer.Home == nil || o.Usage.Engine.CCUsage == nil || o.Usage.Engine.CCUsage.FindNPX == nil || o.Usage.Engine.CCUsage.Run == nil || o.Usage.WatchFactory == nil || o.Usage.Clock == nil || o.Usage.SamplerFactory == nil {
		t.Fatal("private fixture may fall through to installed/native adapter")
	}
	home, ok := o.Home()
	if !ok || home == "" || home == "/isolated/test-home" {
		t.Fatal("fixture home is not owned", home)
	}
	if st, e := os.Stat(home); e != nil || !st.IsDir() {
		t.Fatal(st, e)
	}
	if got, ok := o.ProviderHost.LookupEnv("HOME"); !ok || got != home {
		t.Fatal("provider home disagrees", got, home)
	}
	configured := "/must-not-resolve-installed-clickhouse"
	if bin, _ := o.Usage.Engine.Locate(&configured); bin != "" {
		t.Fatal(bin)
	}
	if out, e := o.Usage.Engine.Installer.Runner.Install(context.Background(), t.TempDir()); e == nil || out.Success {
		t.Fatal(out, e)
	}
	if o.Usage.Engine.CCUsage.FindNPX() != "" {
		t.Fatal("private fixture discovered npx")
	}
	if _, e := o.Usage.Engine.CCUsage.Run(context.Background(), "npx", nil); e == nil {
		t.Fatal("private fixture spawned crosscheck")
	}
	if sampler, e := o.Usage.SamplerFactory(); sampler != nil || e == nil {
		t.Fatal("private fixture constructed native sampler")
	}
	one, e := o.Usage.WatchFactory(func(tailer.WatchBatch) {})
	if e != nil {
		t.Fatal(e)
	}
	two, e := o.Usage.WatchFactory(func(tailer.WatchBatch) {})
	if e != nil {
		t.Fatal(e)
	}
	if one == two {
		t.Fatal("restart reused watch ownership")
	}
	one.Close()
	two.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan bool, 1)
	go func() { done <- o.Usage.Clock.Wait(ctx, 3) }()
	select {
	case <-done:
		t.Fatal("private clock advanced native sampler")
	case <-time.After(10 * time.Millisecond):
	}
	cancel()
	if <-done {
		t.Fatal("canceled clock advanced")
	}
}
func TestUsagePrivateBindingKeepsFinalConfigureHome(t *testing.T) {
	home := t.TempDir()
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Home = func() (string, bool) { return home, true } })
	if f.options.Usage == nil {
		t.Fatal("integrated fixture lacks explicit usage")
	}
	got, e := f.options.Usage.Engine.Installer.Home()
	if e != nil || got != home {
		t.Fatal("private adapter lost final Home override", got, home, e)
	}
}
func TestUsageProductionAdaptersRemainNilAndEnabledDefault(t *testing.T) {
	if (BootOptions{}).Usage != nil {
		t.Fatal("production defaults overridden")
	}
	if !usage.DefaultConfig().Enabled {
		t.Fatal("source default usage disabled")
	}
}
