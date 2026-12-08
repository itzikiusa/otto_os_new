package meta

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/auth"
	"otto/internal/core"
)

type fakeUsers struct {
	count int64
	err   error
}

func (f *fakeUsers) Count(context.Context) (int64, error) { return f.count, f.err }

type fakeSettings struct {
	values  map[string]any
	failKey string
	calls   []string
}

func (f *fakeSettings) Get(_ context.Context, key string) (any, error) {
	f.calls = append(f.calls, key)
	if key == f.failKey {
		return nil, core.Error{Kind: core.Internal, Detail: "settings unavailable"}
	}
	return f.values[key], nil
}

type fakeAuth struct {
	value  auth.Context
	err    error
	tokens []string
}

func (f *fakeAuth) Authenticate(_ context.Context, token string) (auth.Context, error) {
	f.tokens = append(f.tokens, token)
	return f.value, f.err
}

type fakeDetector struct {
	calls atomic.Int64
	mu    sync.Mutex
	specs map[string]string
}

func (f *fakeDetector) Detect(_ context.Context, name, program string) ToolStatus {
	f.calls.Add(1)
	f.mu.Lock()
	if f.specs == nil {
		f.specs = map[string]string{}
	}
	f.specs[name] = program
	f.mu.Unlock()
	return ToolStatus{Name: name, Found: true}
}

func serviceFixture(count int64) (*Service, *fakeUsers, *fakeSettings, *fakeAuth, *fakeDetector, *Registry) {
	u := &fakeUsers{count: count}
	settings := &fakeSettings{values: map[string]any{"network_listener": map[string]any{"enabled": true}, "default_provider": "codex"}}
	a := &fakeAuth{}
	d := &fakeDetector{}
	r := registry()
	alt := "http://localhost:7788"
	s := New(Dependencies{Users: u, Settings: settings, Authenticator: a, Providers: r, Probes: NewProbeCache(d, time.Now), Version: "0.2.0+source-build", AltLoopbackBase: func() *string { return &alt }})
	return s, u, settings, a, d, r
}

func TestMetaUnauthenticatedPostOnboardingRedactsWithoutProbing(t *testing.T) {
	s, _, settings, _, detector, _ := serviceFixture(1)
	got, err := s.Meta(context.Background(), http.Header{})
	if err != nil || got.Version != "0.2.0+source-build" || got.APIVersion != 1 || got.NeedsOnboarding || got.NetworkListener || len(got.Tools) != 0 || len(got.Providers) != 0 || got.DefaultProvider != nil || len(got.ModelFlags) != 0 || got.AltLoopbackBase != nil {
		t.Fatalf("redacted=%+v err=%v", got, err)
	}
	if detector.calls.Load() != 0 || len(settings.calls) != 0 {
		t.Fatal("redacted request touched sensitive services")
	}
	encoded, _ := json.Marshal(got)
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(encoded, &fields)
	if len(fields) != 9 || string(fields["tools"]) != "[]" || string(fields["providers"]) != "[]" || string(fields["model_flags"]) != "{}" || string(fields["default_provider"]) != "null" || string(fields["alt_loopback_base"]) != "null" {
		t.Fatalf("source JSON includes redacted empty/null fields: %s", encoded)
	}
}

func TestBeforeOnboardingSeesActualToolAndProviderState(t *testing.T) {
	s, _, _, a, d, r := serviceFixture(0)
	r.SetDisabled([]string{"agy"})
	got, err := s.Meta(context.Background(), nil)
	if err != nil || !got.NeedsOnboarding || !got.NetworkListener || got.DefaultProvider == nil || *got.DefaultProvider != "codex" || got.AltLoopbackBase == nil || *got.AltLoopbackBase != "http://localhost:7788" {
		t.Fatalf("first run=%+v %v", got, err)
	}
	if len(a.tokens) != 0 || !reflect.DeepEqual(got.Providers, []string{"claude", "codex", "shell"}) || len(got.ModelFlags) != 3 || !got.ModelFlags["claude"] || got.ModelFlags["shell"] {
		t.Fatal(got)
	}
	if !reflect.DeepEqual(toolNames(got.Tools), []string{"agy", "claude", "clickhouse", "codex", "git", "shell"}) || d.calls.Load() != 6 {
		t.Fatal("builtin probes remain present even for disabled providers", got.Tools)
	}
}

func toolNames(tools []ToolStatus) []string {
	names := make([]string, len(tools))
	for i, t := range tools {
		names[i] = t.Name
	}
	return names
}

func TestOnlyFullAccountCredentialsRevealMeta(t *testing.T) {
	for _, test := range []struct {
		name   string
		header string
		auth   auth.Context
		err    error
		full   bool
	}{
		{"login", "Bearer valid", auth.Context{}, nil, true},
		{"trimmed", "Bearer  valid  ", auth.Context{}, nil, true},
		{"share", "Bearer share", auth.Context{Scope: &auth.SessionScope{}}, nil, false},
		{"mcp", "Bearer mcp", auth.Context{MCPOnly: true}, nil, false},
		{"invalid", "Bearer invalid", auth.Context{}, errors.New("denied"), false},
		{"wrong-case", "bearer valid", auth.Context{}, nil, false},
		{"empty", "Bearer    ", auth.Context{}, nil, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			s, _, _, a, d, _ := serviceFixture(1)
			a.value, a.err = test.auth, test.err
			h := http.Header{}
			h.Set("Authorization", test.header)
			got, err := s.Meta(context.Background(), h)
			if err != nil {
				t.Fatal(err)
			}
			if (len(got.Tools) > 0) != test.full || (d.calls.Load() > 0) != test.full {
				t.Fatalf("credential detail leak=%+v", got)
			}
		})
	}
}

func TestMetaDefaultFilteringStrictListenerAndErrors(t *testing.T) {
	s, u, settings, _, _, r := serviceFixture(0)
	r.SetDisabled([]string{"codex"})
	for _, value := range []any{"codex", " codex ", "", "missing", false} {
		settings.values["default_provider"] = value
		got, err := s.Meta(context.Background(), nil)
		if err != nil || got.DefaultProvider != nil {
			t.Fatalf("default=%v got=%+v err=%v", value, got, err)
		}
	}
	for _, value := range []any{nil, true, map[string]any{"enabled": "true"}, map[string]any{"enabled": false}} {
		settings.values["network_listener"] = value
		got, err := s.Meta(context.Background(), nil)
		if err != nil || got.NetworkListener {
			t.Fatalf("listener=%v err=%v", value, err)
		}
	}
	settings.failKey = "network_listener"
	if _, err := s.Meta(context.Background(), nil); err == nil {
		t.Fatal("listener read failure swallowed")
	}
	settings.failKey = "default_provider"
	if _, err := s.Meta(context.Background(), nil); err == nil {
		t.Fatal("default read failure swallowed")
	}
	u.err = core.Error{Kind: core.Internal, Detail: "count users"}
	if _, err := s.Meta(context.Background(), nil); err == nil {
		t.Fatal("count error swallowed")
	}
}

func TestContextDependentProviderProbesAreUncheckedIncludingBuiltinOverride(t *testing.T) {
	s, _, _, _, d, r := serviceFixture(0)
	r.Reload(map[string]any{"claude": map[string]any{"cmd": "{cwd}/.venv/bin/agent"}, "custom": map[string]any{"cmd": "/tmp/{sid}/agent"}, "ready": map[string]any{"cmd": "/bin/sh"}})
	got, err := s.Meta(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	names := toolNames(got.Tools)
	if slices.Contains(names, "claude") || slices.Contains(names, "custom") || !slices.Contains(names, "ready") || d.specs["ready"] != "/bin/sh" {
		t.Fatal("configured probe specs", names, d.specs)
	}
}

func TestToolProbeSingleFlightTTLChangedSpecsAndCopyIsolation(t *testing.T) {
	d := &fakeDetector{}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	cache := NewProbeCache(d, func() time.Time { return now })
	specs := map[string]string{"probe": "/bin/sh"}
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tools, err := cache.Get(context.Background(), specs)
			if err != nil || len(tools) != 1 || !tools[0].Found {
				t.Errorf("probe=%+v %v", tools, err)
			}
		}()
	}
	wg.Wait()
	if d.calls.Load() != 1 {
		t.Fatalf("probe calls=%d", d.calls.Load())
	}
	tools, err := cache.Get(context.Background(), specs)
	if err != nil {
		t.Fatal(err)
	}
	tools[0].Name = "mutated"
	now = now.Add(59 * time.Second)
	tools, err = cache.Get(context.Background(), specs)
	if err != nil || tools[0].Name != "probe" || d.calls.Load() != 1 {
		t.Fatal(tools, err)
	}
	now = now.Add(time.Second)
	_, _ = cache.Get(context.Background(), specs)
	if d.calls.Load() != 2 {
		t.Fatal("TTL boundary must reprobe")
	}
	_, _ = cache.Get(context.Background(), map[string]string{"probe": "changed"})
	if d.calls.Load() != 3 {
		t.Fatal("command override did not invalidate")
	}
}

func TestHealthSourceShape(t *testing.T) {
	raw, err := json.Marshal(Health())
	if err != nil || string(raw) != `{"ok":true}` {
		t.Fatalf("health=%s %v", raw, err)
	}
}
