package httpapi

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"otto/internal/access"
)

// The shared template must never share live feature state: these are actual
// per-fixture authentication, plugin registry and grant repositories, exercised
// through their existing HTTP/supervisor boundaries. No plugin is started.
func TestPluginHTTPFeatureFixtureKeepsAuthRegistryAndCloseIsolated(t *testing.T) {
	first := newFixture(t)
	second := newFixture(t)
	if first.root == second.root || first.rootToken == second.rootToken {
		t.Fatal("feature fixtures reused an authentication identity")
	}
	response := second.request(t, "GET", "/api/v1/plugin-admin", first.rootToken, nil)
	if response.StatusCode != 401 {
		t.Fatal("first fixture token authorized access to second fixture", response.StatusCode)
	}
	_ = read(t, response)

	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "otto-plugin.json"), []byte(`{"slug":"fixture-isolated","name":"Private fixture","exec":["./never-started"]}`), 0600); err != nil {
		t.Fatal(err)
	}
	installed, err := first.manager.Install(context.Background(), source)
	if err != nil {
		t.Fatal(err)
	}
	other, err := second.manager.Registry().Get(context.Background(), installed.Slug)
	if err != nil || other != nil {
		t.Fatal("plugin registry row leaked to another feature fixture", err)
	}
	if err := first.grants.SetPluginGrants(context.Background(), first.member, []access.PluginGrant{{Plugin: installed.Slug, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	grants, err := second.grants.PluginGrantsFor(context.Background(), second.member)
	if err != nil || len(grants) != 0 {
		t.Fatal("member plugin grant leaked to another feature fixture", err)
	}

	// Close only original first-fixture owners. Its template and second clone
	// must remain independent; the package closes the template after m.Run.
	first.server.Close()
	if err := first.handler.(*Handler).Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := first.manager.CloseContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := first.store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := first.store.Reader.PingContext(context.Background()); err == nil {
		t.Fatal("closed first fixture store remained usable")
	}
	response = second.request(t, "GET", "/api/v1/plugin-admin", second.rootToken, nil)
	if response.StatusCode != 200 {
		t.Fatal("closing first feature fixture closed or corrupted second", response.StatusCode)
	}
	_ = read(t, response)
	if err := second.store.Reader.PingContext(context.Background()); err != nil {
		t.Fatal("second feature fixture lost its independent database lifetime", err)
	}
}
