//go:build otto_containers_installed_only && (darwin || linux)

package daemon

import (
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"otto/internal/access"
	"otto/internal/spa"
	"otto/internal/state"
)

func TestIntegratedContainersInstalledOnlyDeclinesWithoutHostDial(t *testing.T) {
	var hostRequests, hostDials atomic.Int32
	sentinel := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hostRequests.Add(1)
		http.Error(w, "sentinel received an unexpected call", http.StatusInternalServerError)
	})
	observe := func(_ net.Conn, status http.ConnState) {
		if status == http.StateNew {
			hostDials.Add(1)
		}
	}
	savedSocket := startObservedPrivateDockerFixture(t, sentinel, observe)
	envSocket := startObservedPrivateDockerFixture(t, sentinel, observe)
	noDial := func() {
		t.Helper()
		if hostDials.Load() != 0 || hostRequests.Load() != 0 {
			t.Fatalf("host engine activity: dials=%d requests=%d", hostDials.Load(), hostRequests.Load())
		}
	}
	plugins := t.TempDir()
	witness := filepath.Join(t.TempDir(), "installed-only-frames.ndjson")
	f := integrated(t, func(store *state.Store, opts *BootOptions) {
		writeContainerNetworksSavedContext(t, store, savedSocket)
		opts.Environment = append(opts.Environment,
			envFirstPartyPluginDir+"="+plugins,
			"DOCKER_HOST=unix://"+envSocket,
			"OTTO_CONTAINERS_GO_NETWORKS=0")
	})
	_, root := seedAccount(t, f, "containers-installed-root", true)
	reader, view := seedAccount(t, f, "containers-installed-viewer", false)
	_, denied := seedAccount(t, f, "containers-installed-denied", false)
	if err := f.app.grants.SetGrants(t.Context(), reader.ID, []access.Grant{{Feature: access.Containers, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{"/api/v1/health", "/api/v1/ide/projects", "/api/v1/workspaces/scratch/personal-agents"} {
		status(t, call(t, f.app.handler, http.MethodGet, path, "", root, nil), http.StatusOK)
	}

	routes := []struct {
		op       string
		endpoint string
	}{
		{"networks", containerNetworksRoute},
		{"list", containerListRoute},
		{"stats", containerListRoute + "/app%3Aedge/stats"},
		{"logs", containerListRoute + "/app%3Aedge/logs?tail=2"},
	}
	unavailable := func(credential string) {
		t.Helper()
		for _, route := range routes {
			w := call(t, f.app.handler, http.MethodGet, route.endpoint, "", credential, nil)
			status(t, w, http.StatusBadGateway)
			const want = `{"code":"upstream","message":"upstream: The installed Containers worker is unavailable."}`
			if w.Body.String() != want {
				t.Fatalf("%s unexpected problem: %s", route.op, w.Body)
			}
		}
	}

	unavailable(view)
	noDial()

	installContainerNetworksFixture(t, plugins, "v0.9.5-rc.19", witness, `{"version":1,"error":"unsupported Containers worker operation"}`)
	for _, route := range routes {
		status(t, call(t, f.app.handler, http.MethodGet, route.endpoint, "", "", nil), http.StatusUnauthorized)
		status(t, call(t, f.app.handler, http.MethodGet, route.endpoint, "", denied, nil), http.StatusForbidden)
		status(t, call(t, f.app.handler, http.MethodHead, route.endpoint, "", view, nil), http.StatusForbidden)
	}
	if _, err := os.Stat(witness); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("denied callers launched a worker: %v", err)
	}

	unavailable(view)
	frameBytes, err := os.ReadFile(witness)
	if err != nil {
		t.Fatal(err)
	}
	frames := bytes.Split(bytes.TrimSuffix(frameBytes, []byte{'\n'}), []byte{'\n'})
	if len(frames) != len(routes) {
		t.Fatalf("unexpected dispatch count: %s", frameBytes)
	}
	for i, frame := range frames {
		var r struct {
			Version int                `json:"version"`
			Input   containerReadInput `json:"input"`
		}
		if err := json.Unmarshal(frame, &r); err != nil || r.Version != 1 ||
			r.Input.Operation != routes[i].op || r.Input.Socket != savedSocket {
			t.Fatalf("same-context handoff %d failed: %s %v", i, frame, err)
		}
	}
	noDial()

	// Active package exists with a healthy result. The installed-only build
	// requires it even when the default build's Networks preview flag is zero.
	raw := strings.NewReplacer("\n", "", "\t", "").Replace(containerNetworksFixtureRaw)
	installContainerNetworksFixture(t, plugins, "v0.9.5-rc.20", witness, `{"version":1,"output":`+raw+`}`)
	assertContainerNetworksWire(t, call(t, f.app.handler, http.MethodGet, containerNetworksRoute, "", view, nil))
	noDial()
	worker, ok := spa.NewFirstPartyPluginUI(plugins).ResolveActive("containers")
	if !ok {
		t.Fatal("temporary fixture package did not attest")
	}
	before, err := os.ReadFile(witness)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(worker.Worker.Path, []byte("tampered fixture bytes"), 0o700); err != nil {
		t.Fatal(err)
	}
	unavailable(view)
	if after, err := os.ReadFile(witness); err != nil || !bytes.Equal(after, before) {
		t.Fatalf("tampered package executed: %q %v", after, err)
	}
	noDial()
}
