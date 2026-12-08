package meta

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"otto/internal/core"
)

func host() Host {
	return Host{LookupEnv: func(key string) (string, bool) {
		switch key {
		case "HOME":
			return "/Users/current user", true
		case "SHELL":
			return "/bin/test-shell", true
		}
		return "", false
	}, ResolvesOnPath: func(program string) bool { return program == "/bin/sh" }}
}
func registry() *Registry { return NewRegistry(nil, host()) }
func args(t *testing.T, r *Registry, name string, resume bool) []string {
	t.Helper()
	command, err := r.BuildSpec(name, "SID", "/tmp/cwd", resume)
	if err != nil {
		t.Fatal(err)
	}
	return command.Args
}

func TestSkipPermissionsOnByDefaultAndOffDropsOnlyFlags(t *testing.T) {
	r := registry()
	if !r.SkipPermissions() {
		t.Fatal("source defaults on")
	}
	for _, name := range []string{"claude", "codex", "agy"} {
		for _, resume := range []bool{false, true} {
			if !strings.Contains(strings.Join(args(t, r, name, resume), " "), "dangerously") {
				t.Fatalf("missing bypass %s resume=%v", name, resume)
			}
		}
	}
	r.SetSkipPermissions(false, nil)
	for _, name := range []string{"claude", "codex", "agy"} {
		for _, resume := range []bool{false, true} {
			if strings.Contains(strings.Join(args(t, r, name, resume), " "), "dangerously") {
				t.Fatalf("bypass retained %s resume=%v", name, resume)
			}
		}
	}
	if !slices.Contains(args(t, r, "claude", false), "--session-id") || !slices.Contains(args(t, r, "codex", false), "--search") || !slices.Contains(args(t, r, "agy", false), "--add-dir=/tmp/cwd") {
		t.Fatal("non-bypass arguments lost")
	}
}

func TestBuiltinCommandTemplatesAndCapabilities(t *testing.T) {
	r := registry()
	want := map[string][]string{
		"claude": {"--session-id", "SID", "--dangerously-skip-permissions", "--add-dir=/Users/current user"},
		"codex":  {"--dangerously-bypass-approvals-and-sandbox", "--search"},
		"agy":    {"--dangerously-skip-permissions", "--add-dir=/tmp/cwd", "--add-dir=/Users/current user"},
		"shell":  {"-l"},
	}
	for name, expected := range want {
		if actual := args(t, r, name, false); !reflect.DeepEqual(actual, expected) {
			t.Fatalf("%s=%v want %v", name, actual, expected)
		}
	}
	if !reflect.DeepEqual(args(t, r, "codex", true), []string{"resume", "--dangerously-bypass-approvals-and-sandbox", "--search", "SID"}) {
		t.Fatal("codex resume")
	}
	if !reflect.DeepEqual(args(t, r, "agy", true), []string{"--conversation", "SID", "--dangerously-skip-permissions", "--add-dir=/tmp/cwd", "--add-dir=/Users/current user"}) {
		t.Fatal("agy resume")
	}
	for _, name := range []string{"claude", "codex", "agy"} {
		if !r.SupportsModel(name) || !r.SupportsResume(name) || !reflect.DeepEqual(r.ModelArgsTemplate(name), []string{"--model", "{model}"}) {
			t.Fatal(name)
		}
	}
	if r.SupportsModel("shell") || r.SupportsResume("shell") || r.CapturesSessionID("claude") || !r.CapturesSessionID("codex") || !r.CapturesSessionID("agy") || r.SupportsModel("unknown") {
		t.Fatal("provider capabilities")
	}
	command, err := r.BuildSpec("shell", "SID", "/tmp/cwd", false)
	if err != nil || command.Program != "/bin/test-shell" || command.Cwd == nil || *command.Cwd != "/tmp/cwd" || command.Env == nil || len(command.Env) != 0 {
		t.Fatalf("shell command=%+v %v", command, err)
	}
	_, err = r.BuildSpec("unknown", "s", "/tmp", false)
	var p core.Error
	if !errors.As(err, &p) || p.Kind != core.Invalid || p.Detail != "unknown provider 'unknown'" {
		t.Fatal(err)
	}
	_, err = r.BuildSpec("shell", "s", "/tmp", true)
	if !errors.As(err, &p) || p.Detail != "provider 'shell' has no resume" {
		t.Fatal(err)
	}
}

func TestDisabledProvidersHiddenButStillSpawnableAndReloadPreservesSkip(t *testing.T) {
	r := registry()
	r.SetDisabled([]string{" agy ", "", "agy", "unknown"})
	if slices.Contains(r.Names(), "agy") || !reflect.DeepEqual(r.DisabledNames(), []string{"agy", "unknown"}) {
		t.Fatal(r.Names(), r.DisabledNames())
	}
	if _, err := r.BuildSpec("agy", "S", "/tmp", true); err != nil {
		t.Fatal(err)
	}
	r.SetSkipPermissions(false, nil)
	r.Reload(nil)
	if r.SkipPermissions() || slices.Contains(r.Names(), "agy") || strings.Contains(strings.Join(args(t, r, "claude", false), " "), "dangerously") {
		t.Fatal("reload lost settings")
	}
	r.SetDisabled(nil)
	if !slices.Contains(r.Names(), "agy") {
		t.Fatal("reenable")
	}
}

func TestResolveDefaultSkipsDisabledAndCorePrecedence(t *testing.T) {
	r := registry()
	if r.ResolveDefault([]string{" ", " codex "}) != "codex" || r.ResolveDefault(nil) != "claude" {
		t.Fatal("defaults")
	}
	r.SetDisabled([]string{"codex"})
	if r.ResolveDefault([]string{"codex"}) != "claude" {
		t.Fatal("disabled default")
	}
	r.SetDisabled([]string{"codex", "claude"})
	if r.ResolveDefault(nil) != "agy" {
		t.Fatal("sorted enabled fallback")
	}
	r.SetDisabled([]string{"agy", "claude", "codex", "shell"})
	if r.ResolveDefault(nil) != "claude" {
		t.Fatal("empty enabled set fallback")
	}
	for _, test := range []struct {
		values []string
		want   string
	}{{[]string{"codex", "agy", "shell"}, "codex"}, {[]string{"", "agy", "shell"}, "agy"}, {[]string{"", "", "shell"}, "shell"}, {[]string{"   ", ""}, "claude"}, {nil, "claude"}} {
		if got := ResolveProvider(test.values); got != test.want {
			t.Fatalf("resolve=%s", got)
		}
	}
	if WorkspaceDefault(map[string]any{"default_provider": "codex"}) != "codex" || WorkspaceDefault(map[string]any{"default_provider": 42}) != "" || GlobalDefault("agy") != "agy" || GlobalDefault(true) != "" || GlobalDefault(nil) != "" {
		t.Fatal("JSON default extraction")
	}
}

func TestOverridesReplaceWholeSpecsAndMalformedMapIsIgnoredAtomically(t *testing.T) {
	overrides := map[string]any{
		"grok":     map[string]any{"cmd": "grok", "model_args": []string{"-m", "{model}"}, "update_command": "  grok update  ", "resume_args": []string{}},
		"kilo":     map[string]any{"cmd": "kilo", "update_command": "   "},
		"opencode": map[string]any{"cmd": "opencode", "model_args": []string{}},
		"claude":   map[string]any{"cmd": "my-claude"},
	}
	r := NewRegistry(overrides, host())
	if !reflect.DeepEqual(r.ModelArgsTemplate("grok"), []string{"-m", "{model}"}) || !r.SupportsResume("grok") || r.SupportsModel("kilo") || r.SupportsModel("opencode") || r.SupportsModel("claude") || r.SupportsResume("claude") || r.CapturesSessionID("claude") {
		t.Fatal("override is not whole-spec replacement")
	}
	commands := r.UpdateCommands()
	if len(commands) != 3 || commands[2].Provider != "grok" || commands[2].Command != "  grok update  " {
		t.Fatalf("update commands=%+v", commands)
	}
	for _, raw := range []string{`{"custom":{"cmd":"ok"},"broken":{}}`, `{"custom":{"cmd":null}}`, `{"custom":{"cmd":"ok","args":null}}`, `{"custom":{"cmd":"ok","args":[null]}}`, `[]`, `null`} {
		var value any
		_ = json.Unmarshal([]byte(raw), &value)
		r.Reload(value)
		if !reflect.DeepEqual(r.Names(), []string{"agy", "claude", "codex", "shell"}) || !r.SupportsModel("claude") {
			t.Fatalf("malformed overrides partially applied: %s %v", raw, r.Names())
		}
	}
}

func TestUnresolvedCustomCommandUsesLoginShellAndTemplates(t *testing.T) {
	r := NewRegistry(map[string]any{"alias": map[string]any{"cmd": "otto-alias", "args": []string{"--session-id", "{sid}", "{cwd}"}}, "plain": map[string]any{"cmd": "/bin/sh", "args": []string{"-c", "true"}}, "templated": map[string]any{"cmd": "{cwd}/{sid}", "args": []string{}}}, host())
	spec, err := r.BuildSpec("alias", "SID", "/tmp/a b", false)
	if err != nil || spec.Program != "/bin/test-shell" || !reflect.DeepEqual(spec.Args, []string{"-ilc", "otto-alias \"$@\"", "otto-alias", "--session-id", "SID", "/tmp/a b"}) {
		t.Fatalf("alias spec=%+v %v", spec, err)
	}
	spec, err = r.BuildSpec("plain", "S", "/tmp", false)
	if err != nil || spec.Program != "/bin/sh" || !reflect.DeepEqual(spec.Args, []string{"-c", "true"}) {
		t.Fatalf("direct=%+v %v", spec, err)
	}
	spec, err = r.BuildSpec("templated", "S", "/tmp", false)
	if err != nil || spec.Args[2] != "/tmp/S" {
		t.Fatalf("command template=%+v %v", spec, err)
	}
	fallback := host()
	fallback.LookupEnv = func(string) (string, bool) { return "", false }
	r = NewRegistry(nil, fallback)
	if command, err := r.BuildSpec("shell", "s", "/tmp", false); err != nil || command.Program != "/bin/zsh" {
		t.Fatal(command, err)
	}
	if slices.Contains(args(t, r, "claude", false), "--add-dir=") {
		t.Fatal("unset home appended")
	}
}

func TestRegistryCopiesAndConcurrentReloads(t *testing.T) {
	r := registry()
	template := r.ModelArgsTemplate("claude")
	template[0] = "mutated"
	if r.ModelArgsTemplate("claude")[0] != "--model" {
		t.Fatal("template escaped by reference")
	}
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				if i%2 == 0 {
					r.SetSkipPermissions(j%2 == 0, nil)
					r.SetDisabled([]string{"shell"})
					r.Reload(nil)
				} else {
					_ = r.Names()
					_ = r.SupportsModel("codex")
					_, _ = r.BuildSpec("claude", "S", "/tmp", false)
				}
			}
		}(i)
	}
	wg.Wait()
}

func TestLoadRegistryUsesTypedSettingsDefaultsAndErrors(t *testing.T) {
	settings := &fakeSettings{values: map[string]any{"providers": map[string]any{"custom": map[string]any{"cmd": "alias"}}, "agent_skip_permissions": false, "disabled_providers": []any{" codex ", ""}}}
	r, err := LoadRegistry(context.Background(), settings, host())
	if err != nil || r.SkipPermissions() || slices.Contains(r.Names(), "codex") || !slices.Contains(r.Names(), "custom") {
		t.Fatalf("loaded=%v err=%v", r, err)
	}
	settings.values["agent_skip_permissions"] = "false"
	settings.values["disabled_providers"] = []any{"codex", 42}
	r, err = LoadRegistry(context.Background(), settings, host())
	if err != nil || !r.SkipPermissions() || !slices.Contains(r.Names(), "codex") {
		t.Fatal("malformed typed settings must use source defaults", err)
	}
	for _, key := range []string{"providers", "agent_skip_permissions", "disabled_providers"} {
		settings.failKey = key
		_, err = LoadRegistry(context.Background(), settings, host())
		if err == nil || !strings.Contains(err.Error(), "read "+key+" setting:") {
			t.Fatalf("missing source error context %s: %v", key, err)
		}
	}
}
