package sessionmanager

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"otto/internal/pty"
	"otto/internal/sandbox"
	"otto/internal/sessionmodel"
)

type sandboxSettings struct {
	value any
	err   error
}

func (s sandboxSettings) Get(context.Context, string) (any, error) { return s.value, s.err }

func TestSandboxSourceSelectionReadonlyForceExemptionsAndOptionalSettingErrors(t *testing.T) {
	m, _, _, ws := fixture(t)
	ctx := context.Background()
	row := sessionmodel.Session{Kind: sessionmodel.Agent, Provider: "claude", CWD: ws.RootPath, Meta: json.RawMessage(`{}`)}
	for _, tc := range []struct {
		name     string
		settings sandboxSettings
		meta     string
		kind     sessionmodel.Kind
		want     *sandbox.NetworkPolicy
	}{
		{"absent", sandboxSettings{}, `{}`, sessionmodel.Agent, nil},
		{"read error optional", sandboxSettings{err: errors.New("fixture")}, `{}`, sessionmodel.Agent, nil},
		{"enabled loopback", sandboxSettings{value: map[string]any{"enabled": true, "network": "loopback"}}, `{}`, sessionmodel.Agent, networkPtr(sandbox.LoopbackOnly)},
		{"readonly overrides disabled", sandboxSettings{value: map[string]any{"enabled": false, "network": "none"}}, `{"read_only":true}`, sessionmodel.Agent, networkPtr(sandbox.Full)},
		{"readonly overrides exemption", sandboxSettings{value: map[string]any{"enabled": true, "exempt_providers": []any{"claude"}}}, `{"read_only":true}`, sessionmodel.Agent, networkPtr(sandbox.Full)},
		{"normal exemption", sandboxSettings{value: map[string]any{"enabled": true, "exempt_providers": []any{"claude"}}}, `{}`, sessionmodel.Agent, nil},
		{"connection never confined", sandboxSettings{value: map[string]any{"enabled": true}}, `{"read_only":true}`, sessionmodel.Connection, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m.options.Settings = tc.settings
			row.Meta = json.RawMessage(tc.meta)
			row.Kind = tc.kind
			got := m.sandboxNetwork(ctx, row)
			if (got == nil) != (tc.want == nil) || got != nil && *got != *tc.want {
				t.Fatalf("network=%v want %v", got, tc.want)
			}
		})
	}
}
func networkPtr(p sandbox.NetworkPolicy) *sandbox.NetworkPolicy { return &p }

func TestSandboxWrapIsLastAndUsesOnlyPrivateCacheAndProviderHome(t *testing.T) {
	if !sandbox.IsSupported() {
		t.Skip("source runtime is absent on this host; pure decision matrix runs everywhere")
	}
	m, _, _, ws := fixture(t)
	m.options.Home = t.TempDir()
	m.options.DataDir = t.TempDir()
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv("CARGO_HOME", filepath.Join(m.options.Home, ".cargo"))
	t.Setenv("GRADLE_USER_HOME", filepath.Join(m.options.Home, ".gradle"))
	shadow := filepath.Join(t.TempDir(), "codex-home")
	if e := os.MkdirAll(shadow, 0700); e != nil {
		t.Fatal(e)
	}
	spec := pty.CommandSpec{Program: "/private/fixture-agent", Args: []string{"context-arg", "account-arg"}, Env: [][2]string{{"CODEX_HOME", shadow}, {"PGHOST", "127.0.0.1"}}}
	row := sessionmodel.Session{ID: "private-fixture", Kind: sessionmodel.Agent, Provider: "codex", CWD: ws.RootPath, Meta: json.RawMessage(`{"read_only":true}`)}
	m.applySandbox(context.Background(), &spec, row)
	if spec.Program != "/usr/bin/sandbox-exec" || len(spec.Args) < 5 || spec.Args[0] != "-p" {
		t.Fatalf("not an actual sandbox spec: %#v", spec)
	}
	if tail := spec.Args[len(spec.Args)-3:]; strings.Join(tail, "|") != "/private/fixture-agent|context-arg|account-arg" {
		t.Fatalf("lost fully injected argv: %#v", tail)
	}
	policy := spec.Args[1]
	if !strings.Contains(policy, shadow) || !strings.Contains(policy, "(allow network-outbound)") {
		t.Fatal("missing source shadow-home or forced-full network")
	}
	cache := filepath.Join(os.TempDir(), "otto-agent-cache", row.ID)
	found := false
	for _, kv := range spec.Env {
		if kv[0] == "XDG_CACHE_HOME" && strings.HasPrefix(kv[1], cache) {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing source private cache env: %#v", spec.Env)
	}
}
