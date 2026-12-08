//go:build darwin || linux

package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"otto/internal/access"
	"otto/internal/spa"
	"otto/internal/state"
)

const containerNetworksFixtureRaw = `[
	{"Id":"builtin000000","Name":"bridge","Labels":null},
	{"Id":" sha256:1234567890123456 ","Name":" zebra ","Scope":"  ","Driver":" bridge ","Internal":true,"Attachable":"true",
	 "Created":" 2026-12-06T11:00:00Z ","IPAM":{"Config":[{"Subnet":" 10.44.0.0/16 ","Gateway":"10.44.0.1"},{"Subnet":"ignored"}]},
	 "Containers":{"b-connection-0001":{"Name":" api ","IPv4Address":" 10.44.0.3/16 "},"a-connection-0002":{"Name":"api"},"c-connection-0003":{"Name":"worker"}},
	 "Labels":{"valid":" keeps spaces ","drop":42}},
	{"Id":"alpha","Name":"alpha","Scope":"global","IPAM":{"Config":[{"Gateway":" "}]}}
]`

const containerNetworksFixtureExpected = `{"networks":[{"id":"alpha","short_id":"alpha","name":"alpha","driver":"","scope":"global","internal":false,"attachable":false,"built_in":false,"containers":[],"labels":{}},{"id":"sha256:1234567890123456","short_id":"123456789012","name":"zebra","driver":"bridge","scope":"local","internal":true,"attachable":false,"built_in":false,"subnet":"10.44.0.0/16","gateway":"10.44.0.1","created":"2026-12-06T11:00:00Z","containers":[{"id":"a-connection","name":"api","ipv4_address":""},{"id":"b-connection","name":"api","ipv4_address":"10.44.0.3/16"},{"id":"c-connection","name":"worker","ipv4_address":""}],"labels":{"valid":" keeps spaces "}},{"id":"builtin000000","short_id":"builtin00000","name":"bridge","driver":"","scope":"local","internal":false,"attachable":false,"built_in":true,"containers":[],"labels":{}}]}`

func TestIntegratedContainerNetworksSavedContextWorkerFallbackAndGrants(t *testing.T) {
	if containersInstalledOnly {
		t.Skip("native fallback belongs to the built-in Containers edition")
	}
	pluginRoot := t.TempDir()
	witness := filepath.Join(t.TempDir(), "containers-frames.ndjson")
	workerVersion := "v0.9.5-rc.19"
	raw := strings.NewReplacer("\n", "", "\t", "").Replace(containerNetworksFixtureRaw)
	installContainerNetworksFixture(t, pluginRoot, workerVersion, witness, `{"version":1,"output":`+raw+`}`)
	socket, requests, nativeRequests, conflict := containerNetworksSocketFixture(t)
	otherSocket, otherRequests, _, _ := containerNetworksSocketFixture(t)
	f := integrated(t, func(store *state.Store, o *BootOptions) {
		writeContainerNetworksSavedContext(t, store, socket)
		o.Environment = append(o.Environment, envFirstPartyPluginDir+"="+pluginRoot,
			"OTTO_CONTAINERS_GO_NETWORKS=1", "DOCKER_HOST=unix://"+otherSocket)
	})
	ctx := context.Background()
	viewer, viewerToken := seedAccount(t, f, "fixture-containers-reader", false)
	_, denied := seedAccount(t, f, "fixture-containers-denied", false)
	_, root := seedAccount(t, f, "fixture-containers-root", true)
	if err := f.app.grants.SetGrants(ctx, viewer.ID, []access.Grant{{Feature: access.Containers, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}

	handler := f.app.handler
	status(t, call(t, handler, http.MethodGet, containerNetworksRoute, "", "", nil), http.StatusUnauthorized)
	w := call(t, handler, http.MethodGet, containerNetworksRoute, "", denied, nil)
	status(t, w, http.StatusForbidden)
	if got := w.Body.String(); got != `{"code":"forbidden","message":"forbidden: requires containers:view"}` {
		t.Fatalf("wrong Containers permission result: %s", got)
	}
	w = call(t, handler, http.MethodHead, containerNetworksRoute, "", viewerToken, nil)
	status(t, w, http.StatusForbidden)
	if !strings.Contains(w.Body.String(), "requires containers:edit") {
		t.Fatalf("wrong HEAD permission result: %s", w.Body)
	}
	status(t, call(t, handler, http.MethodPost, containerNetworksRoute, "", root, nil), http.StatusMethodNotAllowed)
	if _, err := os.Stat(witness); !errors.Is(err, os.ErrNotExist) || requests.Load() != 0 || otherRequests.Load() != 0 {
		t.Fatalf("read ran before admission: witness=%v saved=%d other=%d", err, requests.Load(), otherRequests.Load())
	}

	route := containerNetworksRoute + "?socket=unix://" + otherSocket
	assertContainerNetworksWire(t, call(t, handler, http.MethodGet, route, "", viewerToken, nil))
	frame, err := os.ReadFile(witness)
	wantFrame := fmt.Sprintf(`{"version":1,"input":{"operation":"networks","socket":%q}}`+"\n", socket)
	if err != nil || string(frame) != wantFrame || requests.Load() != 0 || otherRequests.Load() != 0 {
		t.Fatalf("verified worker read a different context: %q, %v; native=%d other=%d",
			frame, err, requests.Load(), otherRequests.Load())
	}

	// A well-formed old worker decline keeps the ordinary authorized native GET.
	installContainerNetworksFixture(t, pluginRoot, "v0.9.5-rc.20", witness, `{"version":1,"error":"unsupported Containers worker operation"}`)
	assertContainerNetworksWire(t, call(t, handler, http.MethodGet, route, "", viewerToken, nil))
	later, err := os.ReadFile(witness)
	if err != nil || string(later) != wantFrame+wantFrame || requests.Load() != 1 || nativeRequests.Load() != 1 || otherRequests.Load() != 0 {
		t.Fatalf("fallback targeted another endpoint or duplicated the native GET: %q %v; saved=%d native=%d other=%d",
			later, err, requests.Load(), nativeRequests.Load(), otherRequests.Load())
	}

	conflict.Store(true)
	w = call(t, handler, http.MethodGet, route, "", viewerToken, nil)
	status(t, w, http.StatusConflict)
	if got := w.Body.String(); got != `{"code":"conflict","message":"conflict: fixture network busy"}` {
		t.Fatalf("typed Docker problem changed on fallback: %s", got)
	}
	conflict.Store(false)
	if err := f.app.grants.SetGrants(ctx, viewer.ID, []access.Grant{{Feature: access.Containers, Capability: access.Edit}}); err != nil {
		t.Fatal(err)
	}
	w = call(t, handler, http.MethodHead, route, "", viewerToken, nil)
	status(t, w, http.StatusOK)
	if w.Body.Len() != 0 || requests.Load() != 3 || otherRequests.Load() != 0 {
		t.Fatalf("HEAD response or engine requests changed: body=%q, saved=%d, other=%d", w.Body, requests.Load(), otherRequests.Load())
	}

	writeContainerNetworksSavedContext(t, f.store, otherSocket)
	assertContainerNetworksWire(t, call(t, handler, http.MethodGet, containerNetworksRoute, "", viewerToken, nil))
	if requests.Load() != 3 || otherRequests.Load() != 1 {
		t.Fatalf("saved context replacement retained a stale socket: saved=%d, other=%d", requests.Load(), otherRequests.Load())
	}
}

func TestIntegratedContainerNetworksUsesExactInstalledWorker(t *testing.T) {
	pluginRoot := os.Getenv("OTTO_TEST_CONTAINERS_ACTIVE_ROOT")
	if pluginRoot == "" {
		t.Skip("set OTTO_TEST_CONTAINERS_ACTIVE_ROOT to the pinned first-party Containers tree")
	}
	selected, ok := spa.NewFirstPartyPluginUI(pluginRoot).ResolveActive("containers")
	const sha = "308e2f38f70f52575b41175cade4aba2aa23e09000f525cd026c95075b7b61ef"
	if !ok || selected.Version != "v0.9.5-rc.19" || selected.Worker.SHA256 != sha {
		t.Fatal("fixture requires the exact verified RC.19 Containers worker")
	}
	socket, requests, nativeRequests, _ := containerNetworksSocketFixture(t)
	for _, flag := range []string{"0", "1"} {
		t.Run("worker_"+flag, func(t *testing.T) {
			before, beforeNative := requests.Load(), nativeRequests.Load()
			f := integrated(t, func(store *state.Store, o *BootOptions) {
				writeContainerNetworksSavedContext(t, store, socket)
				o.Environment = append(o.Environment, envFirstPartyPluginDir+"="+pluginRoot, "OTTO_CONTAINERS_GO_NETWORKS="+flag)
			})
			_, root := seedAccount(t, f, "fixture-containers-exact-worker", true)
			assertContainerNetworksWire(t, call(t, f.app.handler, http.MethodGet, containerNetworksRoute, "", root, nil))
			wantNative := int32(0)
			if flag == "0" && !containersInstalledOnly {
				wantNative = 1
			}
			if requests.Load()-before != 1 || nativeRequests.Load()-beforeNative != wantNative {
				t.Fatalf("worker flag %s: engine GETs=%d, native GETs=%d", flag, requests.Load()-before, nativeRequests.Load()-beforeNative)
			}
		})
	}
}

func assertContainerNetworksWire(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	response := w.Result()
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("HTTP status %d, expected inventory", response.StatusCode)
	}
	var body json.RawMessage
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil || string(body) != containerNetworksFixtureExpected {
		t.Fatalf("network inventory contract changed: %s (%v)", body, err)
	}
}

func writeContainerNetworksSavedContext(t *testing.T, store *state.Store, socket string) {
	t.Helper()
	dir, err := ownedStateDirectory(context.Background(), store)
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(map[string]string{"name": "fixture-rootless", "socket_path": "unix://" + socket})
	if err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(dir, "containers-context.json.fixture-tmp")
	if err := os.WriteFile(tmp, body, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, filepath.Join(dir, "containers-context.json")); err != nil {
		t.Fatal(err)
	}
}

func containerNetworksSocketFixture(t *testing.T) (string, *atomic.Int32, *atomic.Int32, *atomic.Bool) {
	t.Helper()
	var requests, nativeRequests atomic.Int32
	var conflict atomic.Bool
	socket := startPrivateDockerFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Close {
			// The native one-off transport requests Connection: close. The
			// exact Go worker retains the accepted socket until its stdin EOF.
			nativeRequests.Add(1)
		}
		if r.Method != http.MethodGet || r.URL.RequestURI() != "/v1.47/networks" ||
			r.Host != "localhost" || r.Header.Get("X-Otto-Background") != "1" || r.Header.Get("X-Kiri-Background") != "1" ||
			r.Header.Get("Authorization") != "" {
			http.Error(w, "wrong private engine request", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if conflict.Load() {
			w.WriteHeader(http.StatusConflict)
			fmt.Fprint(w, `{"message":" fixture network busy "}`)
			return
		}
		fmt.Fprint(w, containerNetworksFixtureRaw)
	}))
	return socket, &requests, &nativeRequests, &conflict
}

func startPrivateDockerFixture(t *testing.T, handler http.Handler) string {
	t.Helper()
	return startObservedPrivateDockerFixture(t, handler, nil)
}

func startObservedPrivateDockerFixture(t *testing.T, handler http.Handler, observe func(net.Conn, http.ConnState)) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "ot-cn-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "docker.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: handler, ConnState: observe}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	t.Cleanup(func() {
		if err := server.Close(); err != nil {
			t.Error(err)
		}
		if err := <-done; !errors.Is(err, http.ErrServerClosed) {
			t.Errorf("private fake engine exit: %v", err)
		}
	})
	return socket
}

func installContainerNetworksFixture(t *testing.T, root, version, witness, reply string) {
	t.Helper()
	writeVerifiedWorkerPackage(t, root, "containers", version)
	base := filepath.Join(root, "containers")
	dir := filepath.Join(base, "versions", version)
	manifestPath := filepath.Join(dir, "otto-plugin.json")
	markerPath := filepath.Join(base, "active.json")
	manifest := readContainerNetworksFixtureDocument(t, manifestPath)
	marker := readContainerNetworksFixtureDocument(t, markerPath)
	uiPath := filepath.Join(dir, "ui", "manifest.json")
	ui := readContainerNetworksFixtureDocument(t, uiPath)
	entry := []byte("export default function PrivateContainersFixture() {}")
	if err := os.WriteFile(filepath.Join(dir, "ui", "containers.mjs"), entry, 0o600); err != nil {
		t.Fatal(err)
	}
	ui["assets"] = map[string]string{"containers.mjs": sha256HexBytes(entry)}
	uiBody := writeContainerNetworksFixtureDocument(t, uiPath, ui)
	manifest["ui"].(map[string]any)["sha256"] = sha256HexBytes(uiBody)
	executable := manifest["executable"].(map[string]any)
	quote := func(value string) string { return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'" }
	program := []byte("#!/bin/sh\nIFS= read -r frame || exit 1\nprintf '%s\\n' \"$frame\" >> " + quote(witness) +
		"\nprintf '%s\\n' " + quote(reply) + "\n")
	if err := os.WriteFile(filepath.Join(dir, executable["file"].(string)), program, 0o700); err != nil {
		t.Fatal(err)
	}
	sha := sha256HexBytes(program)
	executable["sha256"] = sha
	manifestBody := writeContainerNetworksFixtureDocument(t, manifestPath, manifest)
	marker["sha256"] = sha
	marker["package"].(map[string]any)["sha256"] = sha256HexBytes(manifestBody)
	writeContainerNetworksFixtureDocument(t, markerPath, marker)
}

func readContainerNetworksFixtureDocument(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func writeContainerNetworksFixtureDocument(t *testing.T, path string, doc map[string]any) []byte {
	t.Helper()
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return data
}
