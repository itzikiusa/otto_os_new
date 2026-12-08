//go:build darwin || linux

package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"otto/internal/spa"
)

func TestSelectedBrowserWorkerProjectsHistoryWithoutNavigationFacts(t *testing.T) {
	pluginRoot := t.TempDir()
	witness := filepath.Join(t.TempDir(), "worker-stdin.ndjson")
	worker := installBrowserPlannerFixture(t, pluginRoot, "v0.9.6-rc.1",
		[]byte(`{"version":1,"output":{"can_go_back":true,"can_go_forward":false,"target":null}}`+"\n"))
	_, project := selectedBrowserWorker(spa.NewFirstPartyPluginUI(pluginRoot), t.TempDir(), browserPlannerFixtureExecutor(witness))
	if back, forward, ok := project(context.Background(), 2, 3); !ok || !back || forward {
		t.Fatalf("verified history projection: back=%t forward=%t ok=%t", back, forward, ok)
	}
	frame, err := os.ReadFile(witness)
	const expected = `{"version":1,"input":{"operation":"project_history","history":{"index":2,"entry_count":3}}}` + "\n"
	if err != nil || string(frame) != expected {
		t.Fatalf("worker did not receive exactly the control projection: %v", err)
	}
	if err := os.WriteFile(worker, []byte("changed executable"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := project(context.Background(), 2, 3); ok {
		t.Fatal("history controls accepted a changed executable")
	}
	if later, err := os.ReadFile(witness); err != nil || string(later) != expected {
		t.Fatalf("changed executable produced another frame: %v", err)
	}
}

func TestBrowserHistoryDeclinesMalformedOutput(t *testing.T) {
	for _, output := range []string{
		`{"can_go_back":true,"can_go_forward":false,"target":1}`,
		`{"can_go_back":true,"can_go_forward":false}`,
		`{"can_go_back":"true","can_go_forward":false,"target":null}`,
		`{"can_go_back":true,"can_go_forward":null,"target":null}`,
		`{"can_go_back":true,"can_go_forward":false,"target":null,"url":"about:blank"}`,
		`{"can_go_back":true,"can_go_back":false,"can_go_forward":false,"target":null}`,
	} {
		if _, _, ok := decodeBrowserHistory(json.RawMessage(output)); ok {
			t.Fatalf("malformed output accepted: %s", output)
		}
	}
}

func TestSelectedBrowserWorkerDeadlineRejectsLateOutput(t *testing.T) {
	root := t.TempDir()
	installBrowserPlannerFixture(t, root, "v0.9.6-rc.1", []byte("fixture timeout input"))
	called := false
	_, project := selectedBrowserWorker(spa.NewFirstPartyPluginUI(root), t.TempDir(),
		func(ctx context.Context, _ string, _ spa.VerifiedFirstPartyWorker, _ []byte) ([]byte, error) {
			called = true
			deadline, ok := ctx.Deadline()
			if !ok || time.Until(deadline) > 200*time.Millisecond {
				t.Fatal("Browser worker lost its production deadline")
			}
			<-ctx.Done()
			return []byte(`{"version":1,"output":{"can_go_back":true,"can_go_forward":false,"target":null}}` + "\n"), nil
		})
	if _, _, ok := project(context.Background(), 2, 3); ok || !called {
		t.Fatal("Browser did not refuse the late worker reply")
	}
}

func TestSelectedBrowserWorkerRealPrivateLauncher(t *testing.T) {
	root := t.TempDir()
	installBrowserPlannerFixture(t, root, "v0.9.6-rc.1", []byte(`#!/bin/sh
IFS= read -r frame || exit 1
printf '%s\n' "$frame"
`))
	selected, ok := spa.NewFirstPartyPluginUI(root).ResolveActive("browser")
	if !ok || selected.Worker.Path == "" {
		t.Fatal("missing verified Browser fixture worker")
	}
	// Check script exec separately under the existing shared launcher's own
	// two-second bound. The route tests above still run with the Browser limit.
	const frame = `{"version":1,"input":{"operation":"project_history","history":{"index":2,"entry_count":3}}}` + "\n"
	reply, err := callSelectedSavedPlanner(context.Background(), t.TempDir(), selected.Worker, []byte(frame))
	if err != nil || string(reply) != frame {
		t.Fatalf("verified private Browser fixture exec mismatch: %v", err)
	}
}
