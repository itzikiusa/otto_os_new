package daemon

import (
	"context"
	"errors"
	"os"
	"otto/internal/netguard"
	"otto/internal/sqlast"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestBrowserAdaptersCloneAndExplicitEmptyDiscovery(t *testing.T) {
	if cloneBrowserAdapters(nil) != nil {
		t.Fatal("nil defaults lost")
	}
	binary := "/private/absent-fixture-browser"
	in := &BrowserAdapters{Env: []string{}, FixedBins: []string{}, ConfiguredBinary: &binary}
	out := cloneBrowserAdapters(in)
	if out.Env == nil || out.FixedBins == nil || out.ConfiguredBinary == nil {
		t.Fatal("empty replaced by defaults")
	}
	binary = "changed"
	in.Env = append(in.Env, "changed")
	in.FixedBins = append(in.FixedBins, "changed")
	if *out.ConfiguredBinary != "/private/absent-fixture-browser" || len(out.Env) != 0 || len(out.FixedBins) != 0 {
		t.Fatal("clone aliases caller")
	}
	in = &BrowserAdapters{Env: []string{"PATH=/private/bin"}, FixedBins: []string{"/private/fixed"}}
	out = cloneBrowserAdapters(in)
	in.Env[0] = "changed"
	in.FixedBins[0] = "changed"
	if out.Env[0] != "PATH=/private/bin" || out.FixedBins[0] != "/private/fixed" {
		t.Fatal("backing storage aliased")
	}
	out = cloneBrowserAdapters(&BrowserAdapters{})
	if out.Env != nil || out.FixedBins != nil || out.ConfiguredBinary != nil {
		t.Fatal("nil became explicit empty")
	}
	if reflect.TypeOf(BrowserAdapters{}).NumField() != 3 {
		t.Fatal("adapter overrides non-OS authority")
	}
}
func TestBrowserOptsCaptureEnvironmentAndReuseActualBorrowedDependencies(t *testing.T) {
	t.Setenv("OTTO_LIGHTPANDA_BIN", "/private/from-captured-env")
	parser, e := sqlast.NewClient(sqlast.ClientOptions{Executable: filepath.Join(t.TempDir(), "absent-worker"), RequestTimeout: time.Second, IdleTimeout: time.Second, QueueCapacity: 1, Start: func(context.Context, string) (sqlast.Worker, error) {
		return nil, errors.New("private worker unavailable")
	}})
	if e != nil {
		t.Fatal(e)
	}
	defer parser.Close()
	guard := new(netguard.Guard)
	out := browserOpts(nil, "/captured/home", parser, guard)
	if out.Home != "/captured/home" || out.Parser != parser || out.Guard != guard || out.Environment == nil || out.FixedBins != nil || out.ConfiguredBinary == nil || *out.ConfiguredBinary != "/private/from-captured-env" {
		t.Fatal("default capture/dependencies differ", out)
	}
	_ = os.Setenv("OTTO_LIGHTPANDA_BIN", "/private/later-env")
	if *out.ConfiguredBinary != "/private/from-captured-env" {
		t.Fatal("environment was not snapshotted")
	}
	explicit := browserOpts(&BrowserAdapters{Env: []string{}, FixedBins: []string{}}, "/same/home", parser, guard)
	if explicit.Environment == nil || len(explicit.Environment) != 0 || explicit.FixedBins == nil || explicit.ConfiguredBinary != nil {
		t.Fatal("private empties consulted ambient environment", explicit)
	}
	value := "  relative/source-override  "
	in := &BrowserAdapters{Env: []string{"OTTO_LIGHTPANDA_BIN=first", "OTTO_LIGHTPANDA_BIN=last"}, ConfiguredBinary: &value}
	result := browserOpts(in, "/home", parser, guard)
	value = "changed"
	in.Env[0] = "changed"
	if *result.ConfiguredBinary != "  relative/source-override  " || result.Environment[0] != "OTTO_LIGHTPANDA_BIN=first" {
		t.Fatal("override normalized or aliased")
	}
	selected := browserOpts(&BrowserAdapters{Env: []string{"OTTO_LIGHTPANDA_BIN=first", "OTTO_LIGHTPANDA_BIN=last"}}, "/home", parser, guard)
	if selected.ConfiguredBinary == nil || *selected.ConfiguredBinary != "last" {
		t.Fatal("captured effective env lost")
	}
}

func privateBrowserAdapters(t *testing.T) *BrowserAdapters {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "absent-lightpanda")
	return &BrowserAdapters{Env: []string{}, FixedBins: []string{}, ConfiguredBinary: &binary}
}

func TestBrowserServerConstructorRetainsIndependentAdapters(t *testing.T) {
	cfg := testConfig(t)
	options := privateFixtureBootOptions(t)
	options.Browser.Env = []string{"PRIVATE_BROWSER=original"}
	options.Browser.FixedBins = []string{"/private/original-bin"}
	expected := *options.Browser.ConfiguredBinary
	server, e := NewWithOptions(cfg, options)
	if e != nil {
		t.Fatal(e)
	}
	options.Browser.Env[0] = "mutated"
	options.Browser.FixedBins[0] = "mutated"
	*options.Browser.ConfiguredBinary = "mutated"
	kept := server.options.Browser
	if kept.Env[0] != "PRIVATE_BROWSER=original" || kept.FixedBins[0] != "/private/original-bin" || *kept.ConfiguredBinary != expected {
		t.Fatal("server aliases caller's Browser adapters")
	}
	if _, e = os.Stat(cfg.DBPath()); !os.IsNotExist(e) {
		t.Fatal("constructor opened state", e)
	}
	if (BootOptions{}).Browser != nil {
		t.Fatal("production defaults overridden")
	}
}
