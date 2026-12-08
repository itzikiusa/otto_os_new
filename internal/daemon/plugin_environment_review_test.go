package daemon

import (
	"context"
	"io"
	"otto/internal/access"
	"otto/internal/plugins/protocol"
	"otto/internal/plugins/supervisor"
	"otto/internal/secrets"
	"reflect"
	"sync"
	"testing"
)

type pluginEnvironmentChild struct {
	done chan struct{}
	once sync.Once
}

func (c *pluginEnvironmentChild) Wait() error { <-c.done; return nil }
func (c *pluginEnvironmentChild) Kill() error { c.once.Do(func() { close(c.done) }); return nil }

type pluginEnvironmentLauncher struct{ commands chan supervisor.Command }

func (l pluginEnvironmentLauncher) Start(_ context.Context, c supervisor.Command) (supervisor.Child, error) {
	l.commands <- c
	return &pluginEnvironmentChild{done: make(chan struct{})}, nil
}
func TestPluginSourceCompositionCapturesSelectedEnvironmentWithoutSpawn(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  []string
	}{{"selected", []string{"PATH=private-bin:relative-bin", "HOME=private-captured-home", "OTTO_PLUGIN_TOKEN=poison", "PRIVATE_PLUGIN_ENV=selected", "PATH=last-path"}}, {"explicit-empty", []string{}}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newNotificationHostFixture(t)
			supplied := tc.env
			want := append([]string{}, supplied...)
			o := BootOptions{pluginHostAPI: "http://127.0.0.1:1/api/v1/plugin-host", PluginsHome: t.TempDir(), Environment: supplied, Home: func() (string, bool) { return f.dir, true }, Secrets: secrets.NewFileStore(t.TempDir())}
			commands := make(chan supervisor.Command, 2)
			// Pure fake launcher/probe: no executable, socket or HTTP transport is started.
			manager, handler, e := composePluginsWithDependencies(f.store, f.tokens, access.NewGrantsRepo(f.store), f.dir, o, supervisor.Dependencies{Launcher: pluginEnvironmentLauncher{commands}, AllocatePort: func() (int, error) { return 47001, nil }, Probe: func(context.Context, string) error { return nil }, Stdout: io.Discard, Stderr: io.Discard})
			if e != nil {
				t.Fatal(e)
			}
			defer manager.Close()
			if closer, ok := handler.(interface{ Close(context.Context) error }); ok {
				defer closer.Close(context.Background())
			}
			if len(supplied) > 3 {
				supplied[0] = "PATH=caller-mutated-after-composition"
				supplied[3] = "PRIVATE_PLUGIN_ENV=mutated"
			}
			p, e := manager.Registry().Upsert(context.Background(), protocol.Record{Slug: "envfixture", Name: "Env fixture", Exec: []string{"never-executed"}, Source: t.TempDir(), Token: "actual-plugin-token"})
			if e != nil {
				t.Fatal(e)
			}
			if _, e = manager.Enable(context.Background(), p.Slug); e != nil {
				t.Fatal(e)
			}
			got := <-commands
			expected, e := (protocol.Environment{Slug: p.Slug, Port: 47001, Token: p.Token, HostAPI: o.pluginHostAPI, DataDir: f.dir + "/plugins/" + p.Slug}).Apply(want)
			if e != nil {
				t.Fatal(e)
			}
			if !reflect.DeepEqual(got.Env, expected) {
				t.Fatal("plugin command did not use captured environment and protected ABI overlay")
			}
			got.Env[0] = "PATH=child-mutated-copy"
			if _, e = manager.Enable(context.Background(), p.Slug); e != nil {
				t.Fatal(e)
			}
			second := <-commands
			if !reflect.DeepEqual(second.Env, expected) {
				t.Fatal("child command mutation leaked into captured environment owner")
			}
		})
	}
}
