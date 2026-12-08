package daemon

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"otto/internal/access"
	"otto/internal/secrets"
)

func TestPluginSourceActualCompositionHome(t *testing.T) {
	for _, override := range []bool{false, true} {
		t.Run(map[bool]string{false: "selected-home", true: "environment-override"}[override], func(t *testing.T) {
			f := newNotificationHostFixture(t)
			home := t.TempDir()
			expected := filepath.Join(home, "otto-plugins")
			options := BootOptions{pluginHostAPI: "http://127.0.0.1:1/api/v1/plugin-host", Environment: []string{}, Home: func() (string, bool) { return home, true }, Secrets: secrets.NewFileStore(t.TempDir())}
			if override {
				expected = filepath.Join(t.TempDir(), "overridden")
				options.Environment = []string{"OTTO_PLUGINS_HOME=" + expected}
			}
			manager, handler, err := composePlugins(f.store, f.tokens, access.NewGrantsRepo(f.store), f.dir, options)
			if err != nil {
				t.Fatal(err)
			}
			defer manager.Close()
			if closer, ok := handler.(interface{ Close(context.Context) error }); ok {
				defer closer.Close(context.Background())
			}
			source := t.TempDir()
			if err := os.WriteFile(filepath.Join(source, "otto-plugin.json"), []byte(`{"slug":"homefixture","name":"Home fixture","exec":["never-executed"]}`), 0600); err != nil {
				t.Fatal(err)
			}
			record, err := manager.Install(context.Background(), source)
			if err != nil {
				t.Fatal(err)
			}
			if record.Source != filepath.Join(expected, "homefixture") {
				t.Errorf("source plugin home: got %q want %q", record.Source, filepath.Join(expected, "homefixture"))
			}
		})
	}
}

func TestPluginSourceHomePresenceAndRawPathSpelling(t *testing.T) {
	home := func() (string, bool) { return "/selected/alias/..", true }
	for _, tc := range []struct {
		env            []string
		explicit, want string
	}{
		{[]string{}, "", "/selected/alias/../otto-plugins"},
		{[]string{"OTTO_PLUGINS_HOME="}, "", "."},
		{[]string{"OTTO_PLUGINS_HOME=alias/../plugins"}, "", "alias/../plugins"},
		{[]string{"OTTO_PLUGINS_HOME=ignored"}, "/explicit", "/explicit"},
	} {
		if got := pluginSourcesHome(BootOptions{Environment: tc.env, Home: home, PluginsHome: tc.explicit}, "/profile"); got != tc.want {
			t.Errorf("got %q want %q", got, tc.want)
		}
	}
	if got := pluginSourcesHome(BootOptions{Environment: []string{}, Home: func() (string, bool) { return "", false }}, "/profile"); got != "/profile/otto-plugins" {
		t.Fatal(got)
	}
}
