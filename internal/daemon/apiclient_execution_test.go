package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/apiclient"
	"path/filepath"
	"strings"
	"testing"
)

func TestAPIClientHostSavedExecutionBindsActualSharedEngine(t *testing.T) {
	f := newAPIClientHostFixture(t)
	f.allowLocal(t)
	r := f.compose(t, context.Background())
	if r.automations == nil || !r.automations.UsesExecutor(r.executor) {
		t.Fatal("missing actual shared automation engine")
	}
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) { _, _ = w.Write([]byte("real private saved send")) }))
	defer peer.Close()
	saved, err := r.repo.SaveRequest(context.Background(), f.workspace, "", apiclient.UpsertRequest{Name: "Saved", Method: "GET", URL: peer.URL})
	if err != nil {
		t.Fatal(err)
	}
	response := f.call(r, "POST", f.path("requests/"+saved.ID+"/execute"), `{}`)
	if response.Code != 200 || !strings.Contains(response.Body.String(), "real private saved send") {
		t.Fatal(response.Code, response.Body.String())
	}
	automation, err := r.repo.SaveAutomation(context.Background(), f.workspace, "", apiclient.UpsertAutomation{Name: "Actual", Steps: []any{map[string]any{"request_id": saved.ID}}})
	if err != nil {
		t.Fatal(err)
	}
	response = f.call(r, "POST", f.path("automations/"+automation.ID+"/run"), `{}`)
	var result apiclient.RunResult
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || response.Code != 200 || !result.Passed || len(result.Steps) != 1 {
		t.Fatal(response.Code, response.Body.String(), err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := r.automations.Start(context.Background(), f.workspace, "missing", apiclient.Actor{}, apiclient.StartApiAutomationRunReq{}); err == nil {
		t.Fatal("automation accepted after Close")
	}
}
func TestAPIClientExecutionExplicitHelperConfigurationFailsClosed(t *testing.T) {
	f := newAPIClientHostFixture(t)
	r, err := composeAPIClient(context.Background(), f.store, f.tokens, f.policy, f.bus, f.secret, f.guard, apiClientExecutionOptions{ScriptWorkerPath: "relative-not-owned"})
	if err == nil || r != nil {
		t.Fatal("invalid configured helper silently disabled", r, err)
	}
}

func TestAPIClientExecutionOwnsCanonicalScratchDespiteDarwinTMPDIR(t *testing.T) {
	f := newAPIClientHostFixture(t)
	directory, err := ownedStateDirectory(context.Background(), f.store)
	if err != nil {
		t.Fatal(err)
	}
	helperDirectory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	helper := filepath.Join(helperDirectory, "owned-helper")
	if err := os.WriteFile(helper, []byte("inspection-only fixture; never execute\n"), 0700); err != nil {
		t.Fatal(err)
	}
	ambient := t.TempDir()
	t.Setenv("TMPDIR", ambient+string(os.PathSeparator))
	r, err := composeAPIClient(context.Background(), f.store, f.tokens, f.policy, f.bus, f.secret, f.guard, apiClientExecutionOptions{ScriptWorkerPath: helper})
	if err != nil {
		t.Fatal("configured owner inherited noncanonical ambient TMPDIR", err)
	}
	defer r.Close()
	if r.scripts == nil {
		t.Fatal("configured scripts silently disabled")
	}
	directory, err = filepath.EvalSymlinks(directory)
	if err != nil {
		t.Fatal(err)
	}
	scratch := filepath.Join(directory, "tmp", "api-client-scripts")
	info, err := os.Lstat(scratch)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		t.Fatal("missing private owned scratch", info, err)
	}
}

func TestAPIClientExecutionOwnedScratchRefusesSymlinkEscape(t *testing.T) {
	f := newAPIClientHostFixture(t)
	directory, err := ownedStateDirectory(context.Background(), f.store)
	if err != nil {
		t.Fatal(err)
	}
	external, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	helper := filepath.Join(external, "inspection-only-helper")
	if err := os.WriteFile(helper, []byte("never executed\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(external, filepath.Join(directory, "tmp")); err != nil {
		t.Fatal(err)
	}
	r, err := composeAPIClient(context.Background(), f.store, f.tokens, f.policy, f.bus, f.secret, f.guard, apiClientExecutionOptions{ScriptWorkerPath: helper})
	if err == nil || r != nil {
		if r != nil {
			r.Close()
		}
		t.Fatal("owned script scratch followed a symlink escape", err)
	}
	if _, err := os.Lstat(filepath.Join(external, "api-client-scripts")); !os.IsNotExist(err) {
		t.Fatal("constructed job root outside captured owned profile", err)
	}
}
