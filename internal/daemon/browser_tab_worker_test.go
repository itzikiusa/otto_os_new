//go:build darwin || linux

package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"otto/internal/access"
	"otto/internal/browser"
	"otto/internal/spa"
	"otto/internal/state"
	"otto/internal/workspaces"
)

func TestIntegratedBrowserTabPatchUsesVerifiedFirstPartyWorker(t *testing.T) {
	pluginRoot := t.TempDir()
	witness := filepath.Join(t.TempDir(), "worker-stdin.ndjson")
	const selectedVersion = "v0.9.6-rc.1"
	worker := installBrowserPlannerFixture(t, pluginRoot, selectedVersion,
		[]byte(`{"version":1,"output":{"title":"Attested fixture title","fetch_reader_title":false}}`+"\n"))
	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Environment = append(o.Environment, envFirstPartyPluginDir+"="+pluginRoot)
		o.browserWorkerExec = browserPlannerFixtureExecutor(witness)
	})
	ctx := context.Background()
	owner, token := seedAccount(t, f, "browser-tab-worker-owner", true)
	viewer, viewerToken := seedAccount(t, f, "browser-tab-worker-viewer", false)
	workspaceRepo := workspaces.New(f.store)
	ws, err := workspaceRepo.Create(ctx, "Browser tab package fixture", t.TempDir(), owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := workspaceRepo.SetMember(ctx, ws.ID, viewer.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}
	if err := access.NewGrantsRepo(f.store).SetGrants(ctx, viewer.ID, []access.Grant{{Feature: access.Browser, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	list := "/api/v1/workspaces/" + ws.ID + "/browser/tabs"
	w := call(t, f.app.handler, http.MethodPost, list, `{"url":"about:blank"}`, token, nil)
	status(t, w, http.StatusOK)
	var tab browser.Tab
	if err := json.Unmarshal(w.Body.Bytes(), &tab); err != nil || tab.ID == "" {
		t.Fatalf("missing fixture tab: %v", err)
	}
	route := "/api/v1/browser/tabs/" + tab.ID
	patch := func(caller, body string, want int) browser.Tab {
		t.Helper()
		w := call(t, f.app.handler, http.MethodPatch, route, body, caller, nil)
		status(t, w, want)
		var got browser.Tab
		if want == http.StatusOK {
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
		}
		return got
	}
	patch(viewerToken, `{"title":"not allowed"}`, http.StatusForbidden)
	patch(token, `{"mode":"bad","title":"invalid mode"}`, http.StatusBadRequest)
	patch(token, `{"url":"file:///not-read","title":"invalid URL"}`, http.StatusBadRequest)
	if _, err := os.Stat(witness); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("worker ran before host admission: %v", err)
	}

	sub := f.app.eventBus.Subscribe()
	defer sub.Close()
	got := patch(token, `{"mode":"live","url":"about:blank","title":" Synthetic   private input "}`, http.StatusOK)
	if got.ID != tab.ID || got.URL != "about:blank" || got.Mode != "live" || got.Title != "Attested fixture title" {
		t.Fatalf("worker title did not pass through normal host persistence: %+v", got)
	}
	for {
		row, err := sub.TryRecv()
		if err != nil {
			t.Fatalf("ordinary Browser update event missing: %v", err)
		}
		if row.TypeName() == "browser_tab_updated" {
			break
		}
	}
	w = call(t, f.app.handler, http.MethodGet, list, "", token, nil)
	status(t, w, http.StatusOK)
	var persisted []browser.Tab
	if err := json.Unmarshal(w.Body.Bytes(), &persisted); err != nil || len(persisted) != 1 ||
		persisted[0].ID != tab.ID || persisted[0].Title != got.Title {
		t.Fatalf("ordinary Browser list did not retain the planned title: %v", err)
	}
	frame, err := os.ReadFile(witness)
	const expected = `{"version":1,"input":{"operation":"plan_tab_patch","tab_patch":{"mode":"live","current_title":"","navigate":true,"title":" Synthetic   private input "}}}` + "\n"
	if err != nil || string(frame) != expected {
		t.Fatalf("worker did not receive exactly the bounded title projection: %v", err)
	}

	// Replacing a previously verified executable declines dispatch. The same
	// ordinary route retains the built-in normalization and persisted tab URL.
	if err := os.WriteFile(worker, []byte("changed executable"), 0o700); err != nil {
		t.Fatal(err)
	}
	got = patch(token, `{"title":" Native    fallback "}`, http.StatusOK)
	if got.Title != "Native fallback" || got.URL != "about:blank" || got.Mode != "live" {
		t.Fatalf("tampered selection changed ordinary fallback: %+v", got)
	}
	if later, err := os.ReadFile(witness); err != nil || string(later) != string(frame) {
		t.Fatalf("changed worker unexpectedly executed: %v", err)
	}

	// A newly activated worker can reply, but cannot turn a title-only save
	// into a reader fetch or change the host URL. This still preserves the row.
	installBrowserPlannerFixture(t, pluginRoot, "v0.9.6-rc.2",
		[]byte(`{"version":1,"output":{"title":null,"fetch_reader_title":true}}`+"\n"))
	got = patch(token, `{"title":" Denied    worker fetch "}`, http.StatusOK)
	if got.Title != "Denied worker fetch" || got.URL != "about:blank" || got.Mode != "live" {
		t.Fatalf("worker crossed the host navigation boundary: %+v", got)
	}
	if later, err := os.ReadFile(witness); err != nil || len(strings.Split(strings.TrimSuffix(string(later), "\n"), "\n")) != 2 {
		t.Fatalf("replacement worker did not produce the refused plan: %v", err)
	}
}

func installBrowserPlannerFixture(t *testing.T, root, version string, program []byte) string {
	t.Helper()
	writeVerifiedWorkerPackage(t, root, "browser", version)
	base := filepath.Join(root, "browser")
	versionDir := filepath.Join(base, "versions", version)
	asset := fmt.Sprintf("otto-plugin-browser-%s-%s", runtime.GOOS, runtime.GOARCH)
	worker := filepath.Join(versionDir, asset)
	marker := filepath.Join(base, "active.json")
	manifest := filepath.Join(versionDir, "otto-plugin.json")
	if err := os.WriteFile(worker, program, 0o700); err != nil {
		t.Fatal(err)
	}
	mutate := func(path string, change func(map[string]any)) []byte {
		t.Helper()
		var obj map[string]any
		original, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(original, &obj); err != nil {
			t.Fatal(err)
		}
		change(obj)
		updated, err := json.Marshal(obj)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, updated, 0o600); err != nil {
			t.Fatal(err)
		}
		return updated
	}
	entry := []byte("export default function BrowserFixture() {}")
	ui := filepath.Join(versionDir, "ui")
	if err := os.WriteFile(filepath.Join(ui, "browser.mjs"), entry, 0o600); err != nil {
		t.Fatal(err)
	}
	uiBody := mutate(filepath.Join(ui, "manifest.json"), func(obj map[string]any) {
		obj["assets"] = map[string]string{"browser.mjs": sha256HexBytes(entry)}
	})
	sha := sha256HexBytes(program)
	body := mutate(manifest, func(obj map[string]any) {
		obj["executable"].(map[string]any)["sha256"] = sha
		obj["ui"].(map[string]any)["sha256"] = sha256HexBytes(uiBody)
	})
	mutate(marker, func(obj map[string]any) {
		obj["sha256"] = sha
		obj["package"].(map[string]any)["sha256"] = sha256HexBytes(body)
	})
	return worker
}

// Serve the reply stored in the attested fixture bytes without making the
// adapter's 200ms policy a race against macOS cold process startup. A separate
// test covers the real private-copy launcher.
func browserPlannerFixtureExecutor(witness string) browserWorkerExecutor {
	return func(ctx context.Context, tempDir string, worker spa.VerifiedFirstPartyWorker, frame []byte) ([]byte, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		dir, err := os.MkdirTemp(tempDir, "browser-planner-test-")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(dir)
		program := filepath.Join(dir, "worker")
		if err := copyVerifiedSavedPlanner(worker, program); err != nil {
			return nil, err
		}
		reply, err := os.ReadFile(program)
		if err != nil {
			return nil, err
		}
		file, err := os.OpenFile(witness, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
		if err != nil {
			return nil, err
		}
		_, err = file.Write(frame)
		if err := errors.Join(err, file.Close()); err != nil {
			return nil, err
		}
		return reply, nil
	}
}
