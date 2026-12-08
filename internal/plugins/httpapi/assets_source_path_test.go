package httpapi

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"otto/internal/plugins/protocol"
)

func TestSourcePluginUIBaseRetainsSymlinkParentResolution(t *testing.T) {
	f := newFixture(t)
	source := t.TempDir()
	for _, dir := range []string{"physical/deep", "physical/ui", "ui"} {
		if e := os.MkdirAll(filepath.Join(source, dir), 0700); e != nil {
			t.Fatal(e)
		}
	}
	if e := os.Symlink(filepath.Join(source, "physical", "deep"), filepath.Join(source, "alias")); e != nil {
		t.Fatal(e)
	}
	for path, body := range map[string]string{"physical/ui/index.html": "physical-source-ui", "ui/index.html": "lexical-wrong-ui"} {
		if e := os.WriteFile(filepath.Join(source, path), []byte(body), 0600); e != nil {
			t.Fatal(e)
		}
	}
	ui := "alias/../ui"
	if _, e := f.manager.Registry().Upsert(context.Background(), protocol.Record{Slug: "path-ui", Name: "Private path UI", Source: source, Exec: []string{"never-launched"}, UIDir: &ui, Token: "private-path-ui", InstalledAt: "2026-10-24T00:00:00Z"}); e != nil {
		t.Fatal(e)
	}
	if e := f.manager.Registry().SetEnabled(context.Background(), "path-ui", true); e != nil {
		t.Fatal(e)
	}
	response := f.request(t, "GET", "/plugins/path-ui/ui/", "", nil)
	body := string(read(t, response))
	if response.StatusCode != 200 || body != "physical-source-ui" {
		t.Fatal("source PathBuf join must resolve symlink before parent", response.StatusCode, body)
	}
	if strings.Contains(body, "lexical") {
		t.Fatal("lexical sibling served")
	}
	// The wildcard is decoded once after HTTP routing. Preserve its own
	// symlink/parent spelling as well as the manifest's UI-base spelling.
	physicalUI := filepath.Join(source, "physical", "ui")
	if e := os.MkdirAll(filepath.Join(physicalUI, "real", "deep"), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(filepath.Join(physicalUI, "real", "deep"), filepath.Join(physicalUI, "inner-alias")); e != nil {
		t.Fatal(e)
	}
	for name, value := range map[string]string{"real/script.js": "physical-target-script", "script.js": "lexical-wrong-script"} {
		if e := os.WriteFile(filepath.Join(physicalUI, name), []byte(value), 0600); e != nil {
			t.Fatal(e)
		}
	}
	response = f.request(t, "GET", "/plugins/path-ui/ui/inner-alias/%2E%2E/script.js", "", nil)
	body = string(read(t, response))
	if response.StatusCode != 200 || body != "physical-target-script" {
		t.Fatal("source wildcard PathBuf join must preserve parent after symlink", response.StatusCode, body)
	}
}
func TestSourcePluginUIContainmentCanonicalPredicates(t *testing.T) {
	source := t.TempDir()
	if e := os.Mkdir(filepath.Join(source, "ui"), 0700); e != nil {
		t.Fatal(e)
	}
	canonical, e := filepath.EvalSymlinks(source)
	if e != nil {
		t.Fatal(e)
	}
	inside, e := filepath.EvalSymlinks(filepath.Join(source, "ui"))
	if e != nil {
		t.Fatal(e)
	}
	if !under(canonical, inside) {
		t.Fatal("source inside UI rejected")
	}
	for _, escape := range []string{"/", filepath.Dir(source)} {
		candidate, e := filepath.EvalSymlinks(escape)
		if e != nil {
			t.Fatal(e)
		}
		if under(canonical, candidate) {
			t.Fatal("source escaped UI admitted", escape)
		}
	}
}
