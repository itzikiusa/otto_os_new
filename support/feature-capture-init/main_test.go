package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"otto/internal/settings"
	"otto/internal/state"
	"otto/internal/usage"
)

func captureTarget(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "otto-feature-capture-private")
	if e := os.Mkdir(root, 0700); e != nil {
		t.Fatal(e)
	}
	return filepath.Join(root, "data")
}
func TestInitializeActualFreshStateDisablesUsageBeforeAnyDaemon(t *testing.T) {
	dir := captureTarget(t)
	got, e := initialize(context.Background(), dir)
	if e != nil {
		t.Fatal(e)
	}
	if got.UsageEnabled || got.Users != 0 || got.Workspaces != 0 || got.Migrations < 1 {
		t.Fatal(got)
	}
	s, e := state.Open(context.Background(), filepath.Join(dir, "otto.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	c, e := usage.LoadHostConfig(context.Background(), settings.New(s))
	if e != nil || c.Enabled || c.RetentionDays != 180 || c.MetricsIntervalSecs != 60 || c.ClickHousePath != nil {
		t.Fatal(c, e)
	}
	for _, path := range []string{dir, filepath.Join(dir, "otto.db")} {
		v, e := os.Stat(path)
		if e != nil {
			t.Fatal(e)
		}
		want := os.FileMode(0700)
		if strings.HasSuffix(path, ".db") {
			want = 0600
		}
		if v.Mode().Perm() != want {
			t.Fatal(path, v.Mode())
		}
	}
}
func TestInitializeRefusesExistingDataAndNeverOverwrites(t *testing.T) {
	dir := captureTarget(t)
	if e := os.Mkdir(dir, 0700); e != nil {
		t.Fatal(e)
	}
	sentinel := filepath.Join(dir, "otto.db")
	if e := os.WriteFile(sentinel, []byte("preserve bytes"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := initialize(context.Background(), dir); e == nil {
		t.Fatal("existing profile accepted")
	}
	raw, e := os.ReadFile(sentinel)
	if e != nil || string(raw) != "preserve bytes" {
		t.Fatal("existing bytes changed", e)
	}
}
func TestInitializeRejectsImplicitRelativeForeignAndSymlinkParents(t *testing.T) {
	t.Setenv("OTTO_DATA_DIR", captureTarget(t))
	for _, dir := range []string{"", "data", filepath.Join(t.TempDir(), "data")} {
		if _, e := initialize(context.Background(), dir); e == nil {
			t.Fatal("unsafe path accepted", dir)
		}
	}
	actual := captureTarget(t)
	alias := filepath.Join(t.TempDir(), "otto-feature-capture-alias")
	if e := os.Symlink(filepath.Dir(actual), alias); e != nil {
		t.Fatal(e)
	}
	if _, e := initialize(context.Background(), filepath.Join(alias, "data")); e == nil {
		t.Fatal("symlink parent accepted")
	}
}
func TestInitializeCancelledLifetimeDoesNotCreateData(t *testing.T) {
	dir := captureTarget(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e := initialize(ctx, dir); e == nil {
		t.Fatal("cancelled initializer succeeded")
	}
	if _, e := os.Stat(dir); !os.IsNotExist(e) {
		t.Fatal("cancelled initializer created data", e)
	}
}

func TestCaptureOnlyEntryRequiresExplicitPathAndReportsAfterClose(t *testing.T) {
	dir := captureTarget(t)
	t.Setenv("OTTO_DATA_DIR", dir)
	var out, diagnostic bytes.Buffer
	if code := run(context.Background(), nil, &out, &diagnostic); code != 2 || out.Len() != 0 {
		t.Fatal(code, out.String())
	}
	if _, e := os.Stat(dir); !os.IsNotExist(e) {
		t.Fatal("CLI defaulted to environment profile", e)
	}
	out.Reset()
	diagnostic.Reset()
	if code := run(context.Background(), []string{"--data-dir", dir}, &out, &diagnostic); code != 0 {
		t.Fatal(code, diagnostic.String())
	}
	var result initialization
	if e := json.Unmarshal(out.Bytes(), &result); e != nil || result.Schema != 1 || result.UsageEnabled || !result.StateClosed || result.Users != 0 || result.Workspaces != 0 {
		t.Fatal(result, e)
	}
}
